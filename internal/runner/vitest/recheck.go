package vitest

import (
	"fmt"

	"github.com/chsotelo/testcache/internal/cache"
	"github.com/chsotelo/testcache/internal/fingerprint"
	"github.com/chsotelo/testcache/internal/runlog"
)

// staleFailure is a file whose pass is cached and which just failed.
type staleFailure struct {
	env         *runEnv
	parsed      ParsedArgs
	window      *runWindow
	st          *targetState
	failedTests []string
}

// recordStaleFailure drops the cached pass of a file that failed. It quarantines the file
// only when its inputs are still what the pass was stored under; otherwise it returns why
// the failure says nothing about the cache.
func recordStaleFailure(f staleFailure) (inconclusive string) {
	log := f.env.log.With(runlog.ComponentQuarantine)
	if reason := f.window.changedSince(f.env, f.parsed, f.st); reason != "" {
		if err := f.env.store.DeleteEntry(f.st.fullKey); err != nil {
			log.Warn(runlog.EventCacheWriteFailed, "could not delete a cache entry", "file", f.st.relPath, runlog.AttrError, err)
		}
		log.Notice(runlog.EventStaleInconclusive, fmt.Sprintf(
			"%s has a cached pass and failed, but %s; not quarantined", f.st.relPath, reason), "file", f.st.relPath)
		return reason
	}
	if err := quarantineStaleTest(quarantineRequest{env: f.env, st: f.st, failedTests: f.failedTests}); err != nil {
		f.env.logQuarantineFailure(f.st, err)
	}
	return ""
}

// changedSince recomputes the key of a cached pass once the run is over and applies the same
// run-window checks as for storing one. "" means the inputs are identical.
func (w *runWindow) changedSince(env *runEnv, parsed ParsedArgs, st *targetState) string {
	const changed = "its inputs changed during the run"
	pre, watched := w.pre[st]
	if !watched || st.hit == nil || st.variant == nil {
		return "its inputs before the run are unknown"
	}
	now := *env
	now.hasher = env.hasher.WithGitState(fingerprint.LoadGitState(env.proj.RepoRoot))
	now.cfgInputs = w.cfgInputs
	if err := now.loadBaseInputs(); err != nil {
		return "its project files could not be read after the run"
	}
	fileHash, err := now.hasher.HashDependency(st.absPath)
	if err != nil {
		return changed
	}
	baseKey := computeTargetBaseKey(&now, parsed, baseKeyTarget{absPath: st.absPath, fileHash: fileHash, project: pre.project})
	fullKey, ok := now.computeVariantKey(baseKey, *st.variant)
	if !ok || baseKey != pre.baseKey || fullKey != st.fullKey {
		return changed
	}
	deps, ok := now.hashDepPaths(st.variant.Deps)
	if !ok {
		return changed
	}
	deps = append(deps, cache.DepHash{Path: relSlashPath(env.proj.RepoRoot, st.absPath), Hash: fileHash})
	for _, d := range deps {
		if w.rejectDep(&now, d) != "" {
			return changed
		}
	}
	if w.rejectProjectFiles(&now) != "" || w.rejectProjectInputs(&now, pre.project) != "" {
		return changed
	}
	return ""
}
