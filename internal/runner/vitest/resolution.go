package vitest

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/chsotelo/testcache/internal/cache"
	"github.com/chsotelo/testcache/internal/fingerprint"
)

// Which file an import gets is an input no run records: a file that appears next to the one it
// resolved to, or a manifest between them, changes it. Those inputs are derived from the list
// of modules a test ran, the same way when its pass is stored and when it is looked up.

// resolvableExtensions are the ones Vite tries for an import without one, and their relatives.
func resolvableExtensions() []string {
	return []string{".js", ".mjs", ".cjs", ".jsx", ".ts", ".mts", ".cts", ".tsx", ".json"}
}

const manifestName = "package.json"

// runMemo keeps what was already read from the tree for this run. It is dropped when the
// hasher is replaced, which is what happens once Vitest has run and the tree may differ.
type runMemo struct {
	hasher   *fingerprint.Hasher
	digests  map[string]string
	listings map[string]map[string]bool
	modules  map[string][]string
	dirs     map[string][]string
	// sets and derived are keyed by the id of a list of loaded modules, rejected by the
	// dependency on it (see run_window.go).
	sets     map[string][]string
	derived  map[string][]string
	rejected map[string]string
	links    []string
	paths    *realPaths
}

func (e *runEnv) memo() *runMemo {
	if e.runMemo == nil || e.runMemo.hasher != e.hasher {
		e.runMemo = &runMemo{
			hasher: e.hasher, digests: map[string]string{}, listings: map[string]map[string]bool{},
			modules: map[string][]string{}, dirs: map[string][]string{},
			sets: map[string][]string{}, derived: map[string][]string{}, rejected: map[string]string{},
		}
	}
	return e.runMemo
}

// hashDep hashes one recorded dependency, once per run: the files of a suite share most of
// them.
func (e *runEnv) hashDep(dep string) (string, error) {
	memo := e.memo()
	if digest, ok := memo.digests[dep]; ok {
		return digest, nil
	}
	var digest string
	var err error
	if id, kind := fingerprint.SplitDep(dep); kind == fingerprint.DepLoadSet {
		digest, err = e.hashLoadSet(id)
	} else {
		digest, err = e.hasher.HashRecordedDep(dep)
	}
	if err == nil {
		memo.digests[dep] = digest
	}
	return digest, err
}

// hashTestDeps hashes the dependencies a run recorded for a test, plus the ones that follow
// from them.
func (e *runEnv) hashTestDeps(recorded []string) ([]cache.DepHash, bool) {
	hashes, ok := e.hashDepPaths(recorded)
	if !ok {
		return nil, false
	}
	derived := e.derivedDeps(recorded)
	if len(derived) == 0 {
		return hashes, true
	}
	more, ok := e.hashDepPaths(derived)
	if !ok {
		return nil, false
	}
	return append(hashes, more...), true
}

// derivedDeps returns the dependencies that follow from the modules among recorded, sorted.
// It is empty for most tests.
func (e *runEnv) derivedDeps(recorded []string) []string {
	var out []string
	links := e.projectLinks()
	for _, dep := range recorded {
		rel, kind := fingerprint.SplitDep(dep)
		if kind == fingerprint.DepLoadSet {
			out = append(out, e.loadSetDerived(rel)...)
			continue
		}
		// A script recorded by its mode is the test file or a mocked module: resolved like any
		// other, though its content is not a dependency.
		if (kind != fingerprint.DepPlain && kind != fingerprint.DepMode) || !isScriptModule(rel) || strings.ContainsRune(rel, 0) {
			continue
		}
		out = append(out, e.moduleResolutionDeps(rel)...)
		out = append(out, e.linksInto(links, rel)...)
	}
	if len(out) == 0 {
		return nil
	}
	sort.Strings(out)
	return slices.Compact(out)
}

func isScriptModule(rel string) bool {
	ext := path.Ext(rel)
	return ext != ".json" && slices.Contains(resolvableExtensions(), ext)
}

func (e *runEnv) moduleResolutionDeps(rel string) []string {
	memo := e.memo()
	if deps, ok := memo.modules[rel]; ok {
		return deps
	}
	dir, name := path.Dir(rel), path.Base(rel)
	stem := strings.TrimSuffix(name, path.Ext(name))
	deps := e.shadows(dir, stem, name)
	if stem == "index" && dir != "." {
		// "./dir" resolves to dir/index only while no file dir.<ext> exists.
		deps = append(deps, e.shadows(path.Dir(dir), path.Base(dir), "")...)
	}
	deps = append(deps, e.directoryManifests(dir)...)
	memo.modules[rel] = deps
	return deps
}

// shadows lists the files in dir that an import of stem could get, other than itself.
func (e *runEnv) shadows(dir, stem, itself string) []string {
	entries := e.listing(dir)
	var out []string
	for _, ext := range append([]string{""}, resolvableExtensions()...) {
		name := stem + ext
		if isDir, ok := entries[name]; ok && !isDir && name != itself {
			out = append(out, fingerprint.JoinDep(path.Join(dir, name), fingerprint.DepShadow))
		}
	}
	return out
}

// listing maps each entry of a directory to whether it is a directory.
func (e *runEnv) listing(dir string) map[string]bool {
	memo := e.memo()
	if entries, ok := memo.listings[dir]; ok {
		return entries
	}
	entries := map[string]bool{}
	// An unreadable directory shadows nothing: its modules would not load either.
	found, _ := os.ReadDir(filepath.Join(e.proj.RepoRoot, filepath.FromSlash(dir)))
	for _, entry := range found {
		entries[entry.Name()] = entry.IsDir()
	}
	memo.listings[dir] = entries
	return entries
}

// directoryManifests returns the package.json and tsconfig files that apply to a module's
// directory and are not already project files, which the project directory and its ancestors
// hold.
func (e *runEnv) directoryManifests(dir string) []string {
	memo := e.memo()
	if deps, ok := memo.dirs[dir]; ok {
		return deps
	}
	var deps []string
	projectDir := relSlashPath(e.proj.RepoRoot, e.proj.ProjectRoot)
	isProjectDir := dir == "." || dir == projectDir || strings.HasPrefix(projectDir, dir+"/")
	if !isProjectDir {
		entries := e.listing(dir)
		if _, ok := entries[manifestName]; ok {
			deps = append(deps, fingerprint.JoinDep(path.Join(dir, manifestName), fingerprint.DepManifest))
		}
		for _, name := range []string{"tsconfig.json", "jsconfig.json"} {
			if _, ok := entries[name]; ok {
				deps = append(deps, e.tsconfigDeps(path.Join(dir, name))...)
			}
		}
		deps = append(deps, e.directoryManifests(path.Dir(dir))...)
	}
	memo.dirs[dir] = deps
	return deps
}

// tsconfigDeps is a tsconfig and the local files it extends.
func (e *runEnv) tsconfigDeps(rel string) []string {
	abs := joinRepoPath(e.proj.RepoRoot, rel)
	found := map[string]struct{}{abs: {}}
	collectTSConfigExtends(found, abs)
	out := make([]string, 0, len(found))
	for p := range found {
		if r := relSlashPath(e.proj.RepoRoot, p); r != ".." && !strings.HasPrefix(r, "../") {
			out = append(out, fingerprint.JoinDep(r, fingerprint.DepShadow))
		}
	}
	return out
}

// projectLinks lists the symlinks git tracks and those the walk of the project met, once.
func (e *runEnv) projectLinks() []string {
	memo := e.memo()
	if memo.links != nil {
		return memo.links
	}
	links := append([]string{}, e.hasher.TrackedLinks()...)
	if e.discovery != nil {
		for _, p := range e.discovery.walked.links {
			if rel := relSlashPath(e.proj.RepoRoot, p); rel != ".." && !strings.HasPrefix(rel, "../") {
				links = append(links, rel)
			}
		}
	}
	sort.Strings(links)
	memo.links = slices.Compact(links)
	return memo.links
}

// linksInto returns the symlinks that lead to a module or a directory above it: the
// runtime names a module by its real path, so pointing the link elsewhere leaves the recorded
// files untouched.
func (e *runEnv) linksInto(links []string, rel string) []string {
	if len(links) == 0 {
		return nil
	}
	paths := e.realPaths()
	target := paths.resolve(joinRepoPath(e.proj.RepoRoot, rel))
	var out []string
	for _, link := range links {
		to := paths.resolve(joinRepoPath(e.proj.RepoRoot, link))
		if pathWithin(to, target) && !pathWithin(to, paths.realRoot) {
			out = append(out, fingerprint.JoinDep(link, fingerprint.DepLink))
		}
	}
	return out
}
