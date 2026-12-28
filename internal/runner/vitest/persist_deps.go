package vitest

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/chsotelo/testcache/internal/fingerprint"
)

type loadModuleDepsRequest struct {
	paths         *realPaths
	repoRoot      string
	absTestPath   string
	projectName   string
	covDir        string
	staticImports []string
	globIndex     *importGlobIndex
	facts         *moduleFactsIndex
}

// reasonHooksMissing explains a pass that ran without tc's worker hooks: nothing it read,
// spawned or connected to was observed, so it cannot be cached.
const reasonHooksMissing = "tc hooks did not load for this file"

// reasonRepeatedPair explains a run that reported one (project, file) pair twice. Two results
// for one pair cannot share an entry, and the run did not say which project each belongs to.
const reasonRepeatedPair = "a test file ran more than once in the same project"

// hasRepeatedPair reports whether one (project, file) pair appears twice. The same file in
// two projects is two pairs and is cached as two entries.
func hasRepeatedPair(modules []reportModule) bool {
	seen := make(map[string]struct{}, len(modules))
	for _, mod := range modules {
		key := mod.ProjectName + "\x00" + resolveRealPath(mod.TestPath)
		if _, dup := seen[key]; dup {
			return true
		}
		seen[key] = struct{}{}
	}
	return false
}

func readUncacheableReason(covDir, projectName, absTestPath string) string {
	cf, _ := readCoverageFile(covDir, projectName, absTestPath)
	return cf.UncacheableReason
}

func loadModuleDeps(req loadModuleDepsRequest) moduleDepsResult {
	cf, ok := readCoverageFile(req.covDir, req.projectName, req.absTestPath)
	if !ok {
		return moduleDepsResult{uncacheableReason: reasonHooksMissing}
	}
	hasCov := cf.HasCoverage == nil || *cf.HasCoverage
	importers := req.paths.projectModules(cf.ExecutedFiles, req.absTestPath)
	loaded := req.paths.projectModules(cf.LoadedFiles, req.absTestPath)
	executed := cf.ExecutedFiles
	if !hasCov {
		importers, loaded, executed = req.staticImports, req.staticImports, req.staticImports
	}
	all := append([]string{req.absTestPath}, loaded...)
	facts := req.facts.collect(all)
	importers = append(importers, req.facts.starBarrels(all, importers)...)
	uncacheable := firstReason(cf.UncacheableReason, facts.uncacheable)
	ran := append(append(append([]string(nil), executed...), cf.LoadedFiles...), facts.modules...)
	ran = append(ran, facts.mocked...)
	if outside := req.paths.outsideModules(ran); uncacheable == "" && len(outside) > 0 {
		uncacheable = outsideRootReason(req.repoRoot, outside)
	}
	whole, jsonDeps := importers, []string(nil)
	if hasCov {
		whole, jsonDeps = req.paths.splitJSONReads(importers, cf.JSONReads)
	}
	raw := make([]string, 0, len(whole)+len(cf.FsExists)+1)
	raw = append(raw, whole...)
	raw = append(raw, cf.FsExists...)
	raw = append(raw, defaultSnapshotAbsPath(req.absTestPath))
	raw = append(raw, facts.modules...)
	var testDir []string
	if rel := relSlashPath(req.repoRoot, req.paths.resolve(req.absTestPath)); rel != ".." && !strings.HasPrefix(rel, "../") {
		testDir = []string{fingerprint.JoinDep(rel, fingerprint.DepMode)}
	}
	globs, unlisted := collectTestGlobs(collectGlobsRequest{
		repoRoot: req.repoRoot, absTestPath: req.absTestPath,
		// Loading a module runs its eager globs, so a loaded one counts too.
		importers: slices.Concat(importers, facts.sideEffects, loaded), globIndex: req.globIndex, paths: req.paths,
	})
	code := make(map[string]struct{})
	for _, dep := range append(req.paths.normalizeDeps(append(slices.Clone(importers), loaded...)), jsonDeps...) {
		code[dep] = struct{}{}
	}
	deps := slices.Concat(req.paths.normalizeDeps(raw), req.paths.accessDeps(cf, facts, req.absTestPath), jsonDeps, testDir)
	return moduleDepsResult{
		present: cf.FsPresent,
		deps:    deps, globs: globs, loadOnly: loadOnly(deps, req.paths.normalizeDeps(loaded)),
		envVars: normalizeEnvKeys(cf.EnvReads), uncacheableReason: firstReason(uncacheable, unlisted), fallback: !hasCov,
		modules: code,
	}
}

// loadOnly returns the loaded modules whose content no other dependency covers.
func loadOnly(deps, loaded []string) []string {
	covered := make(map[string]struct{}, len(deps))
	for _, d := range deps {
		if _, kind := fingerprint.SplitDep(d); kind == fingerprint.DepPlain || kind == fingerprint.DepRaw {
			covered[depFile(d)] = struct{}{}
		}
	}
	var out []string
	for _, m := range loaded {
		if _, ok := covered[m]; !ok {
			out = append(out, m)
		}
	}
	return out
}

// jsonReadWhole stands for every read of a JSON file.
const jsonReadWhole = "*"

// splitJSONReads takes the JSON files a worker followed key by key out of the modules a test
// depends on as a whole, and returns the dependency on just those keys. A file that was also
// read another way (fs, a bare import, a query) is still listed whole by whoever saw it.
func (r *realPaths) splitJSONReads(modules []string, jsonReads map[string][]string) (whole, partial []string) {
	if len(jsonReads) == 0 {
		return modules, nil
	}
	followed := make(map[string]struct{}, len(jsonReads))
	for p, reads := range jsonReads {
		rp := r.resolve(p)
		if !r.isProjectFile(rp) || slices.Contains(reads, jsonReadWhole) {
			continue
		}
		followed[rp] = struct{}{}
		sorted := slices.Sorted(slices.Values(reads))
		partial = append(partial, fingerprint.JoinJSONReads(relSlashPath(r.repoRoot, rp), slices.Compact(sorted)))
	}
	for _, m := range modules {
		if _, ok := followed[m]; !ok {
			whole = append(whole, m)
		}
	}
	sort.Strings(partial)
	return whole, partial
}

func readCoverageFile(covDir, projectName, absTestPath string) (coverageFile, bool) {
	covPath := filepath.Join(covDir, hashPathHex(projectName+"\x00"+absTestPath)+".json")
	data, err := os.ReadFile(covPath)
	if err != nil {
		return coverageFile{}, false
	}
	var cf coverageFile
	return cf, json.Unmarshal(data, &cf) == nil
}

func defaultSnapshotAbsPath(absTestPath string) string {
	return filepath.Join(filepath.Dir(absTestPath), "__snapshots__", filepath.Base(absTestPath)+".snap")
}

func normalizeEnvKeys(keys []string) []string {
	if len(keys) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(keys))
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		if k == "" {
			continue
		}
		if _, ok := seen[k]; ok {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// realPaths resolves symlinks once per path for a whole run. The test files of a suite load
// mostly the same modules, so resolving them per test file repeats the same system calls
// thousands of times; the workers leave that to this type for the same reason.
type realPaths struct {
	repoRoot   string
	realRoot   string
	runtimeDir string
	resolved   map[string]string
	relative   map[string]string
}

func newRealPaths(repoRoot, runtimeDir string) *realPaths {
	return &realPaths{
		repoRoot:   repoRoot,
		realRoot:   resolveRealPath(repoRoot),
		runtimeDir: resolveRealPath(runtimeDir),
		resolved:   make(map[string]string),
		relative:   make(map[string]string),
	}
}

func (r *realPaths) resolve(p string) string {
	if rp, ok := r.resolved[p]; ok {
		return rp
	}
	rp := resolveRealPath(p)
	r.resolved[p] = rp
	return rp
}

// projectModules resolves the modules a worker reported and keeps the ones a test can depend
// on: files of this repository that are not installed packages, git internals, tc's own
// runtime files or the test file itself. The worker drops installed packages by name before
// reporting; a path that only turns out to be one of these after its symlinks are resolved
// is dropped here.
func (r *realPaths) projectModules(reported []string, absTestPath string) []string {
	out := make([]string, 0, len(reported))
	for _, p := range reported {
		rp := r.resolve(p)
		if rp == absTestPath || !r.isProjectFile(rp) {
			continue
		}
		out = append(out, rp)
	}
	return out
}

func (r *realPaths) isProjectFile(rp string) bool {
	return pathWithin(r.realRoot, rp) && r.isTrackableSource(rp)
}

// isTrackableSource reports whether a path is neither an installed package, nor git
// internals, nor one of tc's own runtime files.
func (r *realPaths) isTrackableSource(rp string) bool {
	return !hasPathSegment(rp, string(dirNodeModules)) && !hasPathSegment(rp, ".git") && !pathWithin(r.runtimeDir, rp)
}

// outsideModules returns the source files a test ran that live outside the repository root,
// sorted. Nothing tracks them, so the test cannot be cached. It happens when no .git marks
// the top of a monorepo (a source archive, a Docker build context) and the package under
// test is taken for the root, or when a linked package lives in another checkout. A path
// that is not a file on disk is a Vite virtual module, not an input.
func (r *realPaths) outsideModules(reported []string) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, p := range reported {
		rp := r.resolve(p)
		if _, dup := seen[rp]; dup || pathWithin(r.realRoot, rp) || !r.isTrackableSource(rp) {
			continue
		}
		seen[rp] = struct{}{}
		if info, err := os.Stat(rp); err != nil || info.IsDir() {
			continue
		}
		out = append(out, rp)
	}
	sort.Strings(out)
	return out
}

// outsideRootReason names the first such module and the root, which is what tells the user
// whether a .git is missing above the project.
func outsideRootReason(repoRoot string, outside []string) string {
	more := ""
	if len(outside) > 1 {
		more = fmt.Sprintf(" and %d more", len(outside)-1)
	}
	return fmt.Sprintf("it runs code outside the repository root, which tc does not track: %s%s (root: %s, the nearest directory with a .git, or the project itself when there is none)",
		relSlashPath(repoRoot, outside[0]), more, repoRoot)
}

func pathWithin(dir, p string) bool {
	return p == dir || strings.HasPrefix(p, dir+string(filepath.Separator))
}

func hasPathSegment(p, segment string) bool {
	sep := string(filepath.Separator)
	return strings.HasSuffix(p, sep+segment) || strings.Contains(p, sep+segment+sep)
}

// accessDeps turns what a test and its modules learnt through the file system into marked
// dependencies: the bytes they read, the directories they listed (the repository root counts
// there), the types and modes they asked for and the symlinks they went through.
func (r *realPaths) accessDeps(cf coverageFile, facts loadedFacts, absTestPath string) []string {
	var out []string
	add := func(paths []string, kind fingerprint.DepKind, rootCounts bool) {
		for _, p := range paths {
			rel := relSlashPath(r.repoRoot, r.resolve(p))
			if rel == ".." || strings.HasPrefix(rel, "../") || (rel == "." && !rootCounts) {
				continue
			}
			// The test file is already part of the key as source; its bytes are another input.
			if p == absTestPath && kind != fingerprint.DepRaw {
				continue
			}
			out = append(out, fingerprint.JoinDep(rel, kind))
		}
	}
	add(cf.FsReads, fingerprint.DepRaw, false)
	add(facts.reads, fingerprint.DepRaw, false)
	add(cf.FsLists, fingerprint.DepPlain, true)
	add(facts.lists, fingerprint.DepPlain, true)
	add(cf.FsTrees, fingerprint.DepTree, true)
	add(cf.FsModes, fingerprint.DepMode, false)
	add(facts.mocked, fingerprint.DepMode, false)
	for _, p := range cf.FsLinks {
		if rel, ok := r.linkPath(p); ok {
			out = append(out, fingerprint.JoinDep(rel, fingerprint.DepLink))
		}
	}
	sort.Strings(out)
	return slices.Compact(out)
}

// linkPath names a path as the test wrote it, relative to the repository root, without
// following the symlinks below the root: those are what the dependency is on.
func (r *realPaths) linkPath(p string) (string, bool) {
	rest := ""
	for dir := filepath.Clean(p); ; {
		if r.resolve(dir) == r.realRoot && rest != "" {
			return filepath.ToSlash(rest), true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		rest = filepath.Join(filepath.Base(dir), rest)
		dir = parent
	}
}

func (r *realPaths) normalizeDeps(absPaths []string) []string {
	seen := make(map[string]struct{}, len(absPaths))
	out := make([]string, 0, len(absPaths))
	for _, p := range absPaths {
		rel, ok := r.relative[p]
		if !ok {
			rel = relSlashPath(r.repoRoot, r.resolve(p))
			r.relative[p] = rel
		}
		if strings.HasPrefix(rel, "..") || rel == "." {
			continue
		}
		if _, ok := seen[rel]; ok {
			continue
		}
		seen[rel] = struct{}{}
		out = append(out, rel)
	}
	sort.Strings(out)
	return out
}
