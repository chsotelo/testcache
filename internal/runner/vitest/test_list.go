package vitest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"sort"
	"time"

	"github.com/chsotelo/testcache/internal/cache"
	"github.com/chsotelo/testcache/internal/lock"
	"github.com/chsotelo/testcache/internal/runlog"
)

// discoveredSet is the full test list of a run, before filters.
type discoveredSet struct {
	items     []listedFile
	walked    walkResult
	scope     *discoveryScope
	key       string
	fromCache bool
	source    string
}

func (e *runEnv) walk(scope *discoveryScope) walkResult {
	match := scope.matcher(e.proj.RepoRoot)
	return walkTree(e.proj.ProjectRoot, resolveRealPath(e.baseCacheDir), match.roots, match)
}

// resolveTestList returns the files Vitest would run without filters. A stored list is used
// only when the scope it was made with is confirmed and no file that can change it did.
func resolveTestList(ctx context.Context, req DiscoverRequest) (discoveredSet, error) {
	env := req.Env
	fp := scopeFingerprint(env, req.Parsed)
	set := discoveredSet{scope: env.loadScope(fp), source: "cache", fromCache: true}
	set.walked = env.walk(set.scope)
	set.key = discoveryKey(fp, req.Parsed, set.walked)
	remember := func() {
		env.discovery = &discoveryMemo{key: set.key, walked: set.walked, scope: set.scope}
	}
	stored := func(trusted bool) bool {
		if set.scope == nil || (!trusted && !set.scope.Confirmed) {
			return false
		}
		rec := env.loadDiscovery(set.key)
		if rec == nil || !allFilesExist(rec.Files) {
			return false
		}
		set.items = discoveryPairs(rec)
		return true
	}
	if stored(!req.AllowNode) {
		if req.AllowNode {
			env.store.TouchDiscovery(set.key)
		}
		remember()
		return set, nil
	}
	if !req.AllowNode {
		set.items, set.fromCache, set.source = fallbackExplainFiles(env, set.walked.candidates), false, "fallback"
		return set, nil
	}

	waited := false
	guard, err := lock.Acquire(filepath.Join(env.store.LocksDir(), "discover-"+fp+".lock"), func() { waited = true })
	if err != nil {
		// The lock only spares listing the files twice.
		env.log.With(runlog.ComponentLock).Warn(runlog.EventCacheWriteFailed,
			"could not take the discovery lock", runlog.AttrError, err)
	} else {
		defer env.releaseGuard(guard)
	}

	// A run that held the lock while this one waited listed the files just now.
	if scope := env.loadScope(fp); scope != nil {
		set.scope = scope
		set.walked = env.walk(scope)
		set.key = discoveryKey(fp, req.Parsed, set.walked)
	}
	if stored(waited) {
		remember()
		return set, nil
	}
	if err := listTests(ctx, req, fp, &set); err != nil {
		return discoveredSet{}, err
	}
	remember()
	return set, nil
}

// listTests asks Vitest for the list. The files are walked before Vitest lists them, so a
// file added meanwhile changes the next key.
func listTests(ctx context.Context, req DiscoverRequest, fp string, set *discoveredSet) error {
	env := req.Env
	set.fromCache, set.source = false, "vitest list"
	fresh := set.scope == nil || !set.scope.Confirmed
	scopeErr := rescope(ctx, req, fp, set, fresh)
	// A project that does not load fails both: `vitest list` says why in Vitest's own words.
	items, err := queryVitestFiles(ctx, env, req.Parsed, nil)
	if err != nil {
		return err
	}
	if scopeErr != nil {
		return scopeErr
	}
	// A project the scope does not know is a new one: its patterns are not walked yet.
	if !set.scope.covers(items) {
		if err := rescope(ctx, req, fp, set, true); err != nil {
			return err
		}
	}
	set.items = items
	env.saveScope(fp, set.scope)
	if err := env.saveDiscovery(set.key, items); err != nil {
		// The next run lists the files again.
		env.log.With(runlog.ComponentDiscover).Warn(runlog.EventCacheWriteFailed,
			"could not save the test file list", runlog.AttrError, err)
	}
	return nil
}

func rescope(ctx context.Context, req DiscoverRequest, fp string, set *discoveredSet, query bool) error {
	if !query {
		return nil
	}
	scope, err := queryScope(ctx, req.Env, req.Parsed)
	if err != nil {
		return err
	}
	set.scope = scope
	set.walked = req.Env.walk(scope)
	set.key = discoveryKey(fp, req.Parsed, set.walked)
	return nil
}

// filterTargets selects what the positional filters select. When the scope cannot say it
// exactly (no scope, or a path through a symlink), Vitest is asked, once per set of filters.
func filterTargets(ctx context.Context, req DiscoverRequest, disc discoveredSet) ([]listedFile, error) {
	env := req.Env
	linked := disc.walked.symlinked || env.proj.LinkedDirs
	if !linked || !req.AllowNode {
		if out, ok := filterListed(env, disc.scope, disc.items, req.Parsed.Positionals); ok {
			return out, nil
		}
		if !req.AllowNode {
			var out []listedFile
			for _, it := range disc.items {
				if matchesFilters(env.proj.ProjectRoot, env.proj.RunDir, it.File, req.Parsed.Positionals) {
					out = append(out, it)
				}
			}
			return out, nil
		}
	}
	key := filteredKey(env, disc.key, req.Parsed.Positionals)
	env.discovery.filtered = key
	confirmed := disc.scope != nil && disc.scope.Confirmed
	if rec := env.loadDiscovery(key); confirmed && rec != nil && allFilesExist(rec.Files) {
		env.store.TouchDiscovery(key)
		return discoveryPairs(rec), nil
	}
	items, err := queryVitestFiles(ctx, env, req.Parsed, req.Parsed.Positionals)
	if err != nil {
		return nil, err
	}
	env.saveFilteredList(key, items)
	return items, nil
}

// filteredKey names one list made with filters.
func filteredKey(env *runEnv, listKey string, filters []string) string {
	h := sha256.New()
	writeHashField(h, "list", listKey)
	writeHashField(h, "cwd", relSlashPath(env.proj.RepoRoot, env.proj.RunDir))
	for _, f := range filters {
		writeHashField(h, "filter", f)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// saveFilteredList stores a list made with filters apart from the project's latest full one.
func (e *runEnv) saveFilteredList(key string, items []listedFile) {
	rec := cache.DiscoveryRecord{Key: key, ProjectRoot: e.relProjectRoot() + "#filtered", UpdatedAt: time.Now().UTC()}
	for _, it := range items {
		rec.Files = append(rec.Files, relSlashPath(e.proj.RepoRoot, it.File))
		rec.Projects = append(rec.Projects, it.ProjectName)
	}
	if err := e.store.SaveDiscovery(rec); err != nil {
		e.log.With(runlog.ComponentDiscover).Warn(runlog.EventCacheWriteFailed,
			"could not save the test file list", runlog.AttrError, err)
	}
}

// confirmDiscovery files the list found before the run under the key the next run will
// compute with the inputs this one reported, so it does not cost a second `vitest list`.
func (e *runEnv) confirmDiscovery(parsed ParsedArgs) {
	memo := e.discovery
	if memo == nil || memo.scope == nil {
		return
	}
	fp := scopeFingerprint(e, parsed)
	key := discoveryKey(fp, parsed, memo.walked)
	if !e.rekeyRecord(memo.key, key) {
		return
	}
	if memo.filtered != "" {
		e.rekeyRecord(memo.filtered, filteredKey(e, key, parsed.Positionals))
	}
	scope := *memo.scope
	scope.Confirmed = true
	e.saveScope(fp, &scope)
}

// rekeyRecord copies a stored list to a new key. It reports whether the list is there.
func (e *runEnv) rekeyRecord(oldKey, newKey string) bool {
	rec := e.store.LoadDiscovery(oldKey)
	if rec == nil || oldKey == newKey {
		return rec != nil
	}
	rec.Key = newKey
	if err := e.store.SaveDiscovery(*rec); err != nil {
		e.log.With(runlog.ComponentDiscover).Warn(runlog.EventCacheWriteFailed,
			"could not save the test file list", runlog.AttrError, err)
		return false
	}
	return true
}

func fallbackExplainFiles(env *runEnv, candidates []string) []listedFile {
	latest := env.loadLatestDiscovery()
	if latest == nil {
		return filesOnly(candidates)
	}
	seen := make(map[string]struct{}, len(latest.Files))
	var out []listedFile
	for _, it := range discoveryPairs(latest) {
		if fileExists(it.File) {
			seen[it.File] = struct{}{}
			out = append(out, it)
		}
	}
	// Include newly added candidate files not present in the stale discovery snapshot.
	for _, c := range candidates {
		if _, ok := seen[c]; !ok {
			if meta, _ := env.store.LoadTestMeta(relSlashPath(env.proj.RepoRoot, c)); meta == nil {
				out = append(out, listedFile{File: c})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].File < out[j].File })
	return out
}

func filesOnly(paths []string) []listedFile {
	out := make([]listedFile, len(paths))
	for i, p := range paths {
		out[i] = listedFile{File: p}
	}
	return out
}
