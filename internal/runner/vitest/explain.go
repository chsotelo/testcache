package vitest

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/chsotelo/testcache/internal/cache"
	"github.com/chsotelo/testcache/internal/config"
	"github.com/chsotelo/testcache/internal/runlog"
)

const (
	hashMissing     = "missing"
	unsetEnvDisplay = "<unset>"
)

// ExplainOptions configures a cache explanation query.
type ExplainOptions struct {
	WorkDir string
	Args    []string
}

// ExplainEntry describes the cache status and miss reason for one test file.
type ExplainEntry struct {
	Path   string
	Cached bool
	Reason string
}

// Explain inspects cacheability and miss causes for test files without starting Node.
func (r *Runner) Explain(ctx context.Context, opts ExplainOptions) ([]ExplainEntry, error) {
	parsed := ParseArgs(opts.Args)
	workDir := resolveRealPath(opts.WorkDir)
	env, err := r.prepareEnv(workDir, parsed, false, runlog.NewLogger(nil, os.Stderr, config.IsVerbose()))
	if err != nil {
		return nil, err
	}

	disc, err := DiscoverTargets(ctx, DiscoverRequest{
		Env: env, WorkDir: workDir, Parsed: parsed, AllowNode: false,
	})
	if err != nil {
		return nil, err
	}

	selected := selectedTargets(disc, parsed)
	entries := make([]ExplainEntry, 0, len(selected.cacheable)+len(selected.excluded)+len(disc.ExcludedByVitest)+len(disc.MissingTargets))
	for _, abs := range disc.MissingTargets {
		entries = append(entries, ExplainEntry{Path: relSlashPath(env.proj.ProjectRoot, abs), Reason: "missing file"})
	}
	if len(parsed.Positionals) > 0 {
		for _, abs := range disc.ExcludedByVitest {
			entries = append(entries, ExplainEntry{Path: relSlashPath(env.proj.ProjectRoot, abs), Reason: "excluded by vitest config"})
		}
	}
	for _, target := range selected.excluded {
		id, _ := env.projects.lookup(target.ProjectName)
		if id.name == "" {
			id.name = target.ProjectName
		}
		rel := printedPath(env.proj.ProjectRoot, id, target.File)
		entries = append(entries, ExplainEntry{Path: displayPath(rel, target.ProjectName), Reason: "excluded by testcache.json"})
	}

	targets, unlisted := nameByRecords(env, selected.cacheable)
	for _, target := range unlisted {
		entries = append(entries, ExplainEntry{Path: relSlashPath(env.proj.ProjectRoot, target.File), Reason: reasonStaleTestList})
	}
	states, err := r.buildTargetStates(env, parsed, targets)
	if err != nil {
		return nil, err
	}
	for _, st := range states {
		relRepo := pairKey(env.proj.RepoRoot, st.project, st.absPath)
		if st.uncacheable != "" {
			entries = append(entries, ExplainEntry{Path: st.relPath, Cached: false, Reason: st.uncacheable})
			continue
		}
		if qEntry, quarantined := env.quarantine.lookupEntry(relRepo); quarantined {
			entries = append(entries, ExplainEntry{
				Path:   st.relPath,
				Cached: false,
				Reason: formatQuarantineExplainReason(qEntry),
			})
			continue
		}
		if env.lookupCachedEntry(st) {
			entries = append(entries, ExplainEntry{Path: st.relPath, Cached: true, Reason: "cached"})
			continue
		}
		entries = append(entries, ExplainEntry{Path: st.relPath, Cached: false, Reason: diagnoseMiss(env, parsed, st)})
	}

	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	return entries, nil
}

// reasonStaleTestList explains a file tc cannot place in a project without running Vitest.
const reasonStaleTestList = "the cached test list is out of date (an input changed), so tc cannot tell which project runs this file: run tc to rebuild it"

// nameByRecords places files in their projects when an input change left only a list of files
// without project names: each project that stored a record of a file gets a pair, so its
// miss is diagnosed against it. unlisted are the files no project has a record of.
func nameByRecords(env *runEnv, targets []discoveredTarget) (named, unlisted []discoveredTarget) {
	if !env.projects.active || len(env.projects.unnamed) > 0 {
		return targets, nil
	}
	for _, target := range targets {
		if target.ProjectName != "" {
			named = append(named, target)
			continue
		}
		found := false
		for _, name := range env.projects.order {
			meta, oldFormat := env.store.LoadTestMeta(pairKey(env.proj.RepoRoot, env.projects.byName[name], target.File))
			if meta != nil || oldFormat != "" {
				named, found = append(named, discoveredTarget{File: target.File, ProjectName: name}), true
			}
		}
		if !found {
			unlisted = append(unlisted, target)
		}
	}
	return named, unlisted
}

func diagnoseMiss(env *runEnv, parsed ParsedArgs, st *targetState) string {
	relRepo := pairKey(env.proj.RepoRoot, st.project, st.absPath)
	meta, oldFmt := env.store.LoadTestMeta(relRepo)
	if oldFmt != "" {
		return fmt.Sprintf("cache format version changed (%s→%s)", oldFmt, cache.FormatVersion)
	}
	if meta == nil {
		return "first run"
	}

	var reasons []string
	if !meta.Passed {
		reasons = append(reasons, "previous run failed")
	}
	baseDiffs := diffBaseInputs(env, parsed, st, meta)
	reasons = append(reasons, baseDiffs...)
	if meta.UncacheableReason != "" && len(baseDiffs) == 0 {
		reasons = append(reasons, meta.UncacheableReason)
	}
	reasons = append(reasons, diffDepsAndEnv(env, meta)...)
	if len(reasons) == 0 {
		if rec, _ := env.store.LoadDeps(st.baseKey); rec == nil {
			return "dependency record missing or evicted"
		}
		return "cache entry missing or evicted"
	}
	return strings.Join(dedupStrings(reasons), "; ")
}
