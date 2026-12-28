package vitest

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/chsotelo/testcache/internal/cache"
	"github.com/chsotelo/testcache/internal/runlog"
	"github.com/chsotelo/testcache/internal/runner"
)

// Runner implements runner.Runner for Vitest.
type Runner struct{}

// New returns a Vitest runner.
func New() *Runner {
	return &Runner{}
}

// Name returns the runner identifier used in cache keys.
func (r *Runner) Name() string {
	return string(pkgVitest)
}

type targetState struct {
	absPath      string
	relPath      string
	fileHash     string
	baseKey      string
	fullKey      string
	fallbackDeps bool
	revalidating bool
	quarantined  bool
	hit          *cache.Entry
	// variant is the dependency list the hit was found under.
	variant *cache.DepVariant
	// project is the Vitest project this pair belongs to. Zero value means the config
	// declares no projects, and the pair is the file alone.
	project projectIdentity
	// uncacheable is why this pair cannot be stored. It still runs.
	uncacheable string
}

// RunTests executes or replays Vitest tests with per-file coverage-aware caching.
func (r *Runner) RunTests(ctx context.Context, opts runner.RunOptions) (int, error) {
	parsed := ParseArgs(opts.Args)
	workDir := resolveRealPath(opts.WorkDir)
	log := runLogger(opts)
	opts.Log = log
	if _, foreign := requestedVitest(workDir, parsed.RootDir); foreign {
		return r.handToVitest(ctx, workDir, opts, "the vitest to run is not the project's own")
	}
	if parsed.BypassCache {
		return r.handToVitest(ctx, workDir, opts, parsed.BypassReason)
	}
	if vitestWouldWatch(parsed, workDir) {
		return r.handToVitest(ctx, workDir, opts, "vitest would watch")
	}
	env, err := r.prepareEnv(workDir, parsed, true, log)
	if err != nil {
		return r.afterFailure(ctx, workDir, opts, err)
	}
	if reason := uncachedReason(env, parsed); reason != "" {
		return r.handToVitest(ctx, workDir, opts, reason)
	}
	if parsed.Changed {
		sources, err := changedFiles(ctx, env.proj.ProjectRoot, parsed.ChangedSince)
		if err != nil {
			// Vitest reports a missing repository or an unknown commit itself.
			log.With(runlog.ComponentDiscover).Info(runlog.EventChangedUnavailable,
				"could not list the changed files; running plain vitest", runlog.AttrError, err)
			return r.runPassthrough(ctx, workDir, opts)
		}
		parsed.RelatedSources = sources
	}
	// Deferred before saveFileHashes, so the cache stays marked as in use until that is done.
	defer env.releaseGuard(env.openCache())
	defer env.saveFileHashes()
	env.attachTrace(opts.Trace)

	discStart := time.Now()
	disc, err := DiscoverTargets(ctx, DiscoverRequest{Env: env, WorkDir: workDir, Parsed: parsed, AllowNode: true})
	if listErr := (listError{}); errors.As(err, &listErr) {
		// The test run still happens: plain Vitest runs it and shows the project's error.
		log.With(runlog.ComponentDiscover).Warn(runlog.EventDiscoveryFailed,
			"vitest list failed; running plain vitest", runlog.AttrError, listErr.detail)
		env.trace.AddAnomaly(runlog.AnomalyDiscoveryFailed, listErr.detail)
		return r.runPassthrough(ctx, workDir, opts)
	}
	if err != nil {
		return r.afterFailure(ctx, workDir, opts, err)
	}
	env.trace.AddPhase(runlog.PhaseDiscover, time.Since(discStart))
	env.logPhase(runlog.PhaseDiscover, time.Since(discStart),
		fmt.Sprintf("%s, %d files", disc.Source, len(disc.Cacheable)+len(disc.ExcludedByTC)))
	if len(disc.Cacheable) == 0 && len(disc.ExcludedByTC) == 0 {
		log.Info(runlog.EventPassthrough, "no test files to cache; running plain vitest")
		return r.runPassthrough(ctx, workDir, opts)
	}

	plan, err := r.buildExecutionPlan(env, parsed, opts, disc)
	if err != nil {
		return r.afterFailure(ctx, workDir, opts, err)
	}
	code, err := r.executeAndReport(ctx, plan)
	if isNotStarted(err) {
		return r.afterFailure(ctx, workDir, opts, err)
	}
	return code, err
}

func (r *Runner) buildExecutionPlan(env *runEnv, parsed ParsedArgs, opts runner.RunOptions, disc DiscoveryResult) (executionPlan, error) {
	hashStart := time.Now()
	selected := selectedTargets(disc, parsed)
	states, err := r.buildTargetStates(env, parsed, selected.cacheable)
	if err != nil {
		return executionPlan{}, err
	}
	env.trace.AddPhase(runlog.PhaseHashing, time.Since(hashStart))
	env.logPhase(runlog.PhaseHashing, time.Since(hashStart), fmt.Sprintf("%d files", len(states)))

	lookupStart := time.Now()
	noCache := opts.NoCache || parsed.NoCache
	noRevalidate := opts.NoRevalidate || parsed.NoRevalidate
	hits, misses := partitionHits(env, states, partitionOptions{noCache: noCache})

	plan := executionPlan{
		env: env, parsed: parsed, opts: opts, noCache: noCache,
		totalFiles: len(selected.cacheable) + len(selected.excluded),
		hits:       hits, misses: misses, excluded: selected.excluded,
	}
	if parsed.Related {
		plan.related = newRelatedSelection(env.proj.ProjectRoot, parsed.RelatedSources)
		plan.related.depFiles = env.depFiles
		plan.related.applyTriggers(env.proj.ProjectRoot, env.rerunTriggers())
		if len(parsed.RelatedSources) == 0 {
			// Vitest selects nothing when no source is given.
			plan.hits, plan.misses, plan.excluded = nil, nil, nil
		}
	}
	if !noRevalidate {
		applyRevalidation(&plan, env.cfg.RevalidateRate, opts.RandFloat64)
	}
	env.trace.AddPhase(runlog.PhaseLookup, time.Since(lookupStart))
	env.logPhase(runlog.PhaseLookup, time.Since(lookupStart),
		fmt.Sprintf("%d hits, %d misses", len(plan.hits), len(plan.misses)))
	return plan, nil
}

type executionPlan struct {
	env        *runEnv
	parsed     ParsedArgs
	opts       runner.RunOptions
	noCache    bool
	totalFiles int
	hits       []*targetState
	misses     []*targetState
	excluded   []discoveredTarget
	// related is set for `vitest related`: cached files are kept only when Vitest would select
	// them, and the files without a cached pass go to Vitest, which picks among them.
	related *relatedSelection
}
