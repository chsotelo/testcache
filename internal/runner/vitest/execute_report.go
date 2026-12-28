package vitest

import (
	"context"
	"fmt"
	"runtime"
	"time"

	"github.com/chsotelo/testcache/internal/cache"
	"github.com/chsotelo/testcache/internal/lock"
	"github.com/chsotelo/testcache/internal/runlog"
)

// Running the misses of a plan, replaying its hits and printing the totals.

func (r *Runner) executeAndReport(ctx context.Context, plan executionPlan) (int, error) {
	hits, misses := plan.hits, plan.misses
	var guards []*lock.Guard
	// A closure: the guards are taken below, after this defer is set.
	defer func() { releaseAll(guards) }()
	if !plan.noCache && len(misses) > 0 {
		guards, misses, hits = r.lockAndRecheck(plan)
	}

	if plan.related != nil {
		hits = plan.related.filter(plan.env.proj.RepoRoot, hits)
	}
	toRun := collectPathsToRun(misses, plan.excluded)
	// Counts are per (project, file). A path handed to Vitest runs in every selected project,
	// so the number of pairs that missed is the number Vitest runs, not the number of paths.
	runPairs := len(misses) + len(plan.excluded)
	// A path Vitest is about to run executes in every selected project. Replaying a hit of
	// that path would print the same (project, file) twice when another project missed: such
	// a hit is held back, counts as run, and its result is checked like any other.
	replay, held := splitReplay(hits, misses)
	counts := traceCounts{discovered: plan.totalFiles, cached: len(replay), run: runPairs + len(held), misses: misses}
	if plan.related == nil {
		plan.env.traceFileCounts(counts)
	}
	exitCode, ran := 0, resultTally{known: true}
	var missing []string
	if len(toRun) > 0 {
		if err := plan.env.store.CheckWritable(); err != nil {
			plan.env.log.With(runlog.ComponentCache).Warn(runlog.EventCacheWriteFailed,
				"the cache directory cannot be written; running plain vitest", runlog.AttrError, err)
			return r.runPassthrough(ctx, resolveRealPath(plan.opts.WorkDir), plan.opts)
		}
		res, err := r.executeMissed(ctx, missedRunRequest{
			env: plan.env, parsed: plan.parsed, toRun: toRun, misses: misses, held: held, opts: plan.opts,
			related: plan.related,
		})
		if err != nil {
			return max(res.exitCode, 1), err
		}
		exitCode, ran, missing = res.exitCode, res.ran, res.missing
		ran.missingFiles = len(missing)
	} else {
		plan.env.logPhase(runlog.PhaseRun, 0, "0 files, skipped")
		plan.env.logPhase(runlog.PhasePersist, 0, "0 saved, skipped")
	}
	releaseAll(guards)
	guards = nil

	totalFiles, runFiles := plan.totalFiles, runPairs
	if plan.related != nil {
		// Vitest ran only the files it found related: count those, not the ones it was given.
		runFiles = ran.files
		totalFiles = len(hits) + runFiles
		counts.discovered, counts.run = totalFiles, runFiles
		plan.env.traceFileCounts(counts)
	}
	if plan.related == nil {
		runFiles += len(held)
	}
	if plan.parsed.FullReport {
		// A machine reads stdout: tc's own lines go to stderr.
		plan.opts.Stdout = plan.opts.Stderr
	}
	cached := replayCachedHits(plan.opts.Stdout, replay)
	savedMs := estimateSaved(replay, savedRun{files: totalFiles, vitestStarted: len(toRun) > 0, cpus: runtime.NumCPU()})
	printCombinedTotals(plan.opts.Stdout, cached, ran)
	plan.env.trace.SetSavedMs(savedMs)
	recordCacheActivity(plan, hits, len(toRun) > 0)
	cachedFiles := len(replay)
	if err := plan.env.store.RecordStats(int64(cachedFiles), int64(runFiles), savedMs); err != nil {
		plan.env.log.With(runlog.ComponentCache).Warn(runlog.EventCacheWriteFailed,
			"could not save the cache statistics", runlog.AttrError, err)
	}
	plan.env.traceMissingResults(missing)
	printRunSummary(plan.opts.Stdout, runSummary{
		totalFiles: totalFiles, cachedFiles: cachedFiles, runFiles: runFiles, savedMs: savedMs,
		shard: plan.parsed.Shard, noReport: runFiles > 0 && !ran.known,
	})
	printMissingResults(plan.opts.Stdout, missing)
	printCachedHint(plan.opts.Stdout, cachedFiles)
	return exitCode, nil
}

func recordCacheActivity(plan executionPlan, hits []*targetState, ranTests bool) {
	gcStart := time.Now()
	defer func() { plan.env.trace.AddPhase(runlog.PhaseGC, time.Since(gcStart)) }()
	if !plan.noCache {
		for _, st := range hits {
			plan.env.store.TouchHit(st.baseKey, st.fullKey)
			plan.env.touchLoadSets(st)
		}
		if ranTests {
			if res, ran := plan.env.store.MaybeRunOpportunisticGC(plan.env.cfg.MaxCacheBytes, plan.env.cfg.MaxAgeDays); ran {
				gcLog := plan.env.log.With(runlog.ComponentGC)
				idle := cache.RemoveIdleRepositories(plan.env.store.BaseDir, plan.env.store.RepoID,
					time.Duration(plan.env.cfg.UserMaxAgeDays)*24*time.Hour, time.Now(), gcLog)
				gcLog.Info(runlog.EventGCDone, "gc collected the cache",
					"removed_files", res.RemovedFiles, "removed_bytes", res.RemovedBytes,
					"remaining_entries", res.RemainingEntries, "remaining_bytes", res.RemainingBytes)
				if idle > 0 {
					gcLog.Info(runlog.EventIdleReposRemoved, "gc removed the caches of unused repositories", "count", idle)
				}
				plan.env.logPhase(runlog.PhaseGC, time.Since(gcStart),
					fmt.Sprintf("%d removed, %d remaining", res.RemovedFiles, res.RemainingEntries))
				return
			}
		}
	}
	plan.env.logPhase(runlog.PhaseGC, time.Since(gcStart), "0 removed, skipped")
}

// splitReplay keeps the hits whose file Vitest will not re-execute. Passing a path as a
// positional runs it in every selected project, so a hit of a path that is also a miss is
// printed by Vitest and must not be printed again from the cache. The held-back hit is not
// a miss: its stored result stays and is not overwritten, unless the file fails.
func splitReplay(hits, misses []*targetState) (replay, held []*targetState) {
	running := make(map[string]struct{}, len(misses))
	for _, st := range misses {
		running[st.absPath] = struct{}{}
	}
	for _, st := range hits {
		if _, run := running[st.absPath]; run {
			held = append(held, st)
			continue
		}
		replay = append(replay, st)
	}
	return replay, held
}

func collectPathsToRun(misses []*targetState, excluded []discoveredTarget) []string {
	seen := make(map[string]struct{}, len(misses)+len(excluded))
	out := make([]string, 0, len(misses)+len(excluded))
	add := func(p string) {
		if _, ok := seen[p]; ok {
			return
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	for _, st := range misses {
		add(st.absPath)
	}
	for _, t := range excluded {
		add(t.File)
	}
	return out
}
