package vitest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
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
	if !hasCov {
		importers, loaded = req.staticImports, req.staticImports
	}
	raw := make([]string, 0, len(importers)+len(cf.FsReads)+1)
	raw = append(raw, importers...)
	raw = append(raw, cf.FsReads...)
	raw = append(raw, defaultSnapshotAbsPath(req.absTestPath))
	raw = append(raw, req.facts.collectDeps(append([]string{req.absTestPath}, loaded...))...)
	globs := collectTestGlobs(collectGlobsRequest{
		repoRoot: req.repoRoot, absTestPath: req.absTestPath,
		importers: importers, globIndex: req.globIndex, paths: req.paths,
	})
	return moduleDepsResult{
		deps: req.paths.normalizeDeps(raw), globs: globs,
		envVars: normalizeEnvKeys(cf.EnvReads), uncacheableReason: cf.UncacheableReason, fallback: !hasCov,
	}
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
	if !pathWithin(r.realRoot, rp) {
		return false
	}
	if hasPathSegment(rp, string(dirNodeModules)) || hasPathSegment(rp, ".git") {
		return false
	}
	return !pathWithin(r.runtimeDir, rp)
}

func pathWithin(dir, p string) bool {
	return p == dir || strings.HasPrefix(p, dir+string(filepath.Separator))
}

func hasPathSegment(p, segment string) bool {
	sep := string(filepath.Separator)
	return strings.HasSuffix(p, sep+segment) || strings.Contains(p, sep+segment+sep)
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
