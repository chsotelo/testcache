package vitest

import (
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/chsotelo/testcache/internal/cache"
	"github.com/chsotelo/testcache/internal/fingerprint"
)

// Type tests (*.test-d.ts) are checked by tsc, never run, so no worker sees what they depend
// on. Vitest runs tsc with --incremental, and the build info tsc writes is tsc's own
// dependency graph: every file of the program, the sha256 of each, the files each one
// references and the files that affect the global scope. tc keys a type test on it.
//
// By default Vitest fails the run on a type error anywhere in the program, not only in type
// tests ("Unhandled Source Error"), so a type test is keyed on the whole program. With
// typecheck.ignoreSourceErrors only its own result counts, and it is keyed on the files it
// reaches.

const (
	tsBuildInfoName = "tsconfig.tmp.tsbuildinfo"
	typecheckerTsc  = "tsc"
	// globAllFiles lists every file under a directory: a new file there can change what an
	// import resolves to, or declare something global.
	globAllFiles = "**/*"
)

// reportTypecheck is how Vitest ran tsc for a project whose type tests ran (tc-reporter.mjs).
type reportTypecheck struct {
	ProjectName        string `json:"projectName"`
	Root               string `json:"root"`
	Checker            string `json:"checker"`
	Build              bool   `json:"build"`
	IgnoreSourceErrors bool   `json:"ignoreSourceErrors"`
	Tsconfig           string `json:"tsconfig,omitempty"`
	PnP                bool   `json:"pnp,omitempty"`
}

// typecheckRun is what the type tests of one run share: the program tsc checked, or why none
// of them can be stored.
type typecheckRun struct {
	reason string
	cfg    reportTypecheck
	prog   tsProgram
	// inputs are files outside the program that decide it: the tsconfig chain and
	// TypeScript's package.json.
	inputs []string
	globs  []cache.GlobDep
}

func prepareTypecheck(env *runEnv, reported []reportTypecheck) *typecheckRun {
	if reason := typecheckConfigReason(reported); reason != "" {
		return &typecheckRun{reason: reason}
	}
	cfg := reported[0]
	if env.proj.VitestPkgDir == "" {
		return &typecheckRun{reason: "tc could not find the vitest package, where Vitest has tsc write its build info"}
	}
	prog, err := readTsBuildInfo(filepath.Join(env.proj.VitestPkgDir, string(dirDist), tsBuildInfoName))
	if err != nil {
		return &typecheckRun{reason: "could not read tsc's build info: " + err.Error()}
	}
	if prog.unreadableVersions() {
		return &typecheckRun{reason: fmt.Sprintf("tsc's build info was written by TypeScript %s, whose file versions tc cannot check", prog.tsVersion)}
	}
	if file, err := prog.mismatchOnDisk(); file != "" {
		if err != nil {
			return &typecheckRun{reason: fmt.Sprintf("could not read %s, a file of the type-checked program (%v)", relSlashPath(env.proj.RepoRoot, file), rootCause(err))}
		}
		return &typecheckRun{reason: fmt.Sprintf("tsc's build info does not match %s on disk, so it is not from this run", relSlashPath(env.proj.RepoRoot, file))}
	}
	inputs, err := tsconfigInputs(cfg.Root, cfg.Tsconfig, env.proj.RepoRoot)
	if err != nil {
		return &typecheckRun{reason: "could not follow the tsconfig of the type check: " + err.Error()}
	}
	tsPkg := prog.typescriptPackage()
	if tsPkg == "" {
		return &typecheckRun{reason: "could not tell which TypeScript checked the type tests"}
	}
	return &typecheckRun{
		cfg: cfg, prog: prog, inputs: append(inputs, tsPkg),
		globs: programGlobs(env.proj.RepoRoot, cfg.Root, prog.files),
	}
}

func typecheckConfigReason(reported []reportTypecheck) string {
	switch {
	case len(reported) == 0:
		return "Vitest did not report how it ran tsc"
	case len(reported) > 1:
		return "type tests ran in more than one project, and every project writes the same tsc build info file"
	}
	cfg := reported[0]
	switch {
	case cfg.Checker != typecheckerTsc:
		return fmt.Sprintf("its type checker is %q, and tc reads only the build info of tsc", cfg.Checker)
	case cfg.Build:
		return "typecheck.build is set, and tsc --build keeps its build info elsewhere"
	case cfg.PnP:
		return "under Yarn PnP Vitest writes tsc's build info to a temporary directory"
	}
	return ""
}

// deps keys one passing type test. Every file is hashed byte for byte: tsc reads comments
// (// @ts-expect-error) and the type-only statements that normalization drops.
func (t *typecheckRun) deps(repoRoot, absTestPath string) moduleDepsResult {
	if t == nil {
		return moduleDepsResult{uncacheableReason: "Vitest did not report how it ran tsc"}
	}
	if t.reason != "" {
		return moduleDepsResult{uncacheableReason: t.reason}
	}
	idx, ok := t.prog.index[absTestPath]
	if !ok || !t.prog.root[idx] {
		return moduleDepsResult{uncacheableReason: "tsc's build info does not list it among the files it checked"}
	}
	files := t.prog.files
	if t.cfg.IgnoreSourceErrors {
		files = t.prog.closure(idx)
	}
	all := append(slices.Clone(files), t.inputs...)
	var outside []string
	seen := make(map[string]struct{}, len(all))
	deps := make([]string, 0, len(all))
	for _, f := range all {
		rel := relSlashPath(repoRoot, f)
		if rel == ".." || strings.HasPrefix(rel, "../") || filepath.IsAbs(rel) {
			outside = append(outside, f)
			continue
		}
		if _, dup := seen[rel]; dup {
			continue
		}
		seen[rel] = struct{}{}
		deps = append(deps, fingerprint.JoinRawDep(rel))
	}
	if len(outside) > 0 {
		sort.Strings(outside)
		return moduleDepsResult{uncacheableReason: outsideRootReason(repoRoot, outside)}
	}
	sort.Strings(deps)
	return moduleDepsResult{deps: deps, globs: t.globs}
}

// programGlobs lists the directories whose new files tsc would see: the project root, and
// each top directory of the program's own files outside it. node_modules is covered by the
// files of the program that come from it.
func programGlobs(repoRoot, root string, files []string) []cache.GlobDep {
	dirs := []string{root}
	for _, f := range files {
		if hasPathSegment(f, string(dirNodeModules)) || pathWithin(root, f) {
			continue
		}
		dirs = append(dirs, filepath.Dir(f))
	}
	sort.Strings(dirs)
	var top []string
	for _, d := range dirs {
		if !slices.ContainsFunc(top, func(t string) bool { return pathWithin(t, d) }) {
			top = append(top, d)
		}
	}
	globs := make([]cache.GlobDep, 0, len(top))
	for _, d := range top {
		rel := relSlashPath(repoRoot, d)
		if rel == ".." || strings.HasPrefix(rel, "../") {
			continue
		}
		globs = append(globs, cache.GlobDep{Glob: globAllFiles, BaseDir: rel})
	}
	return globs
}

// hasTypecheckPass reports whether a type test passed in the run, so tsc's build info is read.
func hasTypecheckPass(mods []reportModule) bool {
	for _, m := range mods {
		if m.Typecheck && m.Passed {
			return true
		}
	}
	return false
}
