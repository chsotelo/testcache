package vitest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/chsotelo/testcache/internal/runlog"
	"github.com/chsotelo/testcache/internal/runner"
)

// VerifyReport summarizes a cache verification run against fresh uncached execution.
type VerifyReport struct {
	CheckedFiles    int
	AgreeingEntries int
	StaleFiles      []string
	NewFailures     []string
	// Unverified are the files Vitest was given and reported nothing about.
	Unverified []string
	// Inconclusive names files that have a cached pass and failed while their inputs
	// changed during the run: that says nothing about the cache.
	Inconclusive []string
}

// Verify runs selected test files uncached, compares outcomes to cached entries for the
// current keys, deletes and quarantines stale entries, and prints a summary report.
func (r *Runner) Verify(ctx context.Context, opts runner.RunOptions) (VerifyReport, int, error) {
	parsed := ParseArgs(opts.Args)
	if parsed.BypassCache || parsed.Related {
		return VerifyReport{}, 2, runner.MarkUsageError(errors.New("verify does not support watch, related or passthrough flags"))
	}
	workDir := resolveRealPath(opts.WorkDir)
	opts.Log = runLogger(opts)
	env, err := r.prepareEnv(workDir, parsed, true, opts.Log)
	if err != nil {
		return VerifyReport{}, 1, err
	}
	if !parsed.supports(env.proj.VitestVersion) || env.proj.ConfigMissing {
		return VerifyReport{}, 2, runner.MarkUsageError(errors.New("verify: vitest does not have an option given, or --config names no file"))
	}
	defer env.releaseGuard(env.openCache())
	defer env.saveFileHashes()
	env.attachTrace(opts.Trace)

	discStart := time.Now()
	disc, err := DiscoverTargets(ctx, DiscoverRequest{
		Env: env, WorkDir: workDir, Parsed: parsed, AllowNode: true,
	})
	if err != nil {
		return VerifyReport{}, 1, err
	}
	env.trace.AddPhase(runlog.PhaseDiscover, time.Since(discStart))
	if len(disc.MissingTargets) > 0 {
		missing := relSlashPath(env.proj.ProjectRoot, disc.MissingTargets[0])
		return VerifyReport{}, 1, runner.MarkUsageError(fmt.Errorf("missing target file: %s", missing))
	}
	if len(disc.Cacheable) == 0 && len(disc.ExcludedByTC) == 0 {
		if opts.Stdout != nil {
			fmt.Fprintln(opts.Stdout, "tc: no matching test files")
		}
		return VerifyReport{}, 0, nil
	}
	return r.runAndCompareVerify(ctx, verifyExecRequest{env: env, parsed: parsed, disc: disc, opts: opts})
}

type verifyExecRequest struct {
	env    *runEnv
	parsed ParsedArgs
	disc   DiscoveryResult
	opts   runner.RunOptions
}

func (r *Runner) runAndCompareVerify(ctx context.Context, req verifyExecRequest) (VerifyReport, int, error) {
	selected := selectedTargets(req.disc, req.parsed)
	states, err := r.buildTargetStates(req.env, req.parsed, selected.cacheable)
	if err != nil {
		return VerifyReport{}, 1, err
	}
	for _, st := range states {
		relRepo := pairKey(req.env.proj.RepoRoot, st.project, st.absPath)
		if st.uncacheable != "" {
			continue
		}
		if _, quarantined := req.env.quarantine.listed(relRepo); !quarantined {
			req.env.lookupCachedEntry(st)
		}
	}
	toRun := collectPathsToRun(states, selected.excluded)
	req.env.traceFileCounts(traceCounts{discovered: len(toRun), run: len(toRun), misses: states})
	window := openRunWindow(req.env, states)
	proc, err := runVitestProcess(ctx, missedRunRequest{
		env: req.env, parsed: req.parsed, toRun: toRun, misses: states, opts: req.opts,
	})
	if proc.runDir != "" {
		defer req.env.removeRunDir(proc.runDir)
		ingestScriptEvents(req.env.log, filepath.Join(proc.runDir, scriptEventsFile))
	}
	if err != nil {
		return VerifyReport{}, proc.exitCode, err
	}
	rep, err := compareVerifyReport(verifyCompareRequest{
		env: req.env, parsed: req.parsed, window: window, states: states,
		reportPath: proc.reportPath, stderr: req.opts.Stderr,
	})
	if err != nil {
		return VerifyReport{}, 1, err
	}
	rep.Unverified = filesWithoutResult(proc.reportPath, states)
	printVerifyReport(req.opts.Stdout, rep)
	if len(rep.StaleFiles) > 0 || len(rep.NewFailures) > 0 || len(rep.Unverified) > 0 || len(rep.Inconclusive) > 0 || proc.exitCode != 0 {
		if proc.exitCode != 0 {
			return rep, proc.exitCode, nil
		}
		return rep, 1, nil
	}
	return rep, 0, nil
}

type verifyCompareRequest struct {
	env        *runEnv
	parsed     ParsedArgs
	window     *runWindow
	states     []*targetState
	reportPath string
	stderr     io.Writer
}

func compareVerifyReport(req verifyCompareRequest) (VerifyReport, error) {
	data, err := os.ReadFile(req.reportPath)
	if err != nil {
		return VerifyReport{}, fmt.Errorf("read vitest report: %w", err)
	}
	var payload reportPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return VerifyReport{}, fmt.Errorf("parse vitest report: %w", err)
	}
	req.env.adoptReportedProjects(payload.Projects)
	byPair := make(map[string]*targetState, len(req.states))
	for _, st := range req.states {
		byPair[st.project.name+"\x00"+st.absPath] = st
	}
	var rep VerifyReport
	for _, mod := range payload.Modules {
		rep.CheckedFiles++
		absMod := resolveRealPath(mod.TestPath)
		st, ok := byPair[mod.ProjectName+"\x00"+absMod]
		if !ok {
			st, ok = byPair["\x00"+absMod]
		}
		if ok && st.hit != nil && st.hit.Passed {
			if mod.Passed {
				rep.AgreeingEntries++
				continue
			}
			inconclusive := recordStaleFailure(staleFailure{
				env: req.env, parsed: req.parsed, window: req.window, st: st, failedTests: mod.FailedTests,
			})
			if inconclusive != "" {
				rep.Inconclusive = append(rep.Inconclusive, st.relPath)
			} else {
				rep.StaleFiles = append(rep.StaleFiles, st.relPath)
			}
			continue
		}
		if !mod.Passed {
			id, _ := req.env.projects.lookup(mod.ProjectName)
			if id.name == "" {
				id.name = mod.ProjectName
			}
			rel := printedPath(req.env.proj.ProjectRoot, id, absMod)
			rep.NewFailures = append(rep.NewFailures, displayPath(rel, mod.ProjectName))
		}
	}
	sort.Strings(rep.StaleFiles)
	sort.Strings(rep.NewFailures)
	sort.Strings(rep.Inconclusive)
	return rep, nil
}

func printVerifyReport(w io.Writer, rep VerifyReport) {
	if w == nil {
		return
	}
	fmt.Fprintf(w, "tc verify: %d checked, %d cached agreeing, %d stale, %d new failures\n",
		rep.CheckedFiles, rep.AgreeingEntries, len(rep.StaleFiles), len(rep.NewFailures))
	for _, f := range rep.StaleFiles {
		fmt.Fprintf(w, "  stale (quarantined): %s\n", f)
	}
	for _, f := range rep.NewFailures {
		fmt.Fprintf(w, "  failed (no cache entry): %s\n", f)
	}
	for _, f := range rep.Unverified {
		fmt.Fprintf(w, "  not verified (vitest reported no result): %s\n", f)
	}
	for _, f := range rep.Inconclusive {
		fmt.Fprintf(w, "  inconclusive (inputs changed during the run): %s\n", f)
	}
}
