package vitest

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"github.com/chsotelo/testcache/internal/cache"
	"github.com/chsotelo/testcache/internal/lock"
	"github.com/chsotelo/testcache/internal/runlog"
	"github.com/chsotelo/testcache/internal/runner"
)

//go:embed assets/wrapper.config.mjs assets/coverage-setup.mjs assets/tc-reporter.mjs assets/worker-hooks.cjs assets/discovery-scope.mjs
var embeddedAssets embed.FS

type runtimeFiles struct {
	wrapperConfig string
	coverageSetup string
	reporter      string
}

type missedRunRequest struct {
	env    *runEnv
	parsed ParsedArgs
	toRun  []string
	misses []*targetState
	// held are cached pairs Vitest runs again because their path also missed elsewhere.
	held []*targetState
	opts runner.RunOptions
	// related, when set, makes Vitest run only the given files that import a source.
	related *relatedSelection
}

type vitestCmdRequest struct {
	env        *runEnv
	parsed     ParsedArgs
	rt         runtimeFiles
	toRun      []string
	covDir     string
	reportPath string
	// onlyFiles names the file that lists toRun for the wrapper config.
	onlyFiles string
	opts      runner.RunOptions
	related   *relatedSelection
}

type vitestProcessResult struct {
	runDir     string
	covDir     string
	reportPath string
	exitCode   int
	wallMs     int64
}

// missedRunResult is what running the missed files produced.
type missedRunResult struct {
	exitCode int
	ran      resultTally
	// missing names the files Vitest was given and reported nothing about.
	missing []string
}

func (r *Runner) executeMissed(ctx context.Context, req missedRunRequest) (missedRunResult, error) {
	window := openRunWindow(req.env, req.misses)
	for _, st := range req.held {
		window.watch(req.env, st)
	}
	proc, err := runVitestProcess(ctx, req)
	if proc.runDir != "" {
		defer req.env.removeRunDir(proc.runDir)
		// Read before anything else: a run that crashed may have said why.
		ingestScriptEvents(req.env.log, filepath.Join(proc.runDir, scriptEventsFile))
	}
	res := missedRunResult{exitCode: proc.exitCode}
	if err != nil {
		return res, err
	}
	res.ran = tallyRunReport(proc.reportPath)
	if req.related == nil {
		// Vitest picks the related files itself: one it left out is not a missing result.
		res.missing = filesWithoutResult(proc.reportPath, req.misses)
	}
	if req.opts.NoCache || req.parsed.NoCache {
		req.env.logPhase(runlog.PhasePersist, 0, "0 saved, skipped")
		return res, nil
	}
	persistStart := time.Now()
	saved, err := persistRunResults(persistResultsRequest{
		env: req.env, parsed: req.parsed, misses: req.misses, held: req.held, covDir: proc.covDir, reportPath: proc.reportPath,
		wallMs: proc.wallMs, runCount: len(req.misses), window: window, stdout: req.opts.Stdout, stderr: req.opts.Stderr,
		exitCode: proc.exitCode, missing: len(res.missing),
	})
	if err != nil {
		req.env.log.With(runlog.ComponentPersist).Warn(runlog.EventPersistFailed, "failed to save cache entries", runlog.AttrError, err)
		req.env.trace.AddAnomaly(runlog.AnomalyInternalError, fmt.Sprintf("failed to save cache entries: %v", err))
	}
	req.env.trace.AddPhase(runlog.PhasePersist, time.Since(persistStart))
	req.env.logPhase(runlog.PhasePersist, time.Since(persistStart), fmt.Sprintf("%d saved, %d misses", saved, len(req.misses)))
	return res, nil
}

func runVitestProcess(ctx context.Context, req missedRunRequest) (vitestProcessResult, error) {
	rt, err := materializeAssets(req.env.store.RuntimeDir())
	if err != nil {
		return vitestProcessResult{exitCode: 1}, notStarted(err)
	}
	slotStart := time.Now()
	semGuard, err := lock.AcquireSlot(req.env.store.LocksDir(), string(pkgVitest)+"-"+req.env.store.CheckoutID, req.env.cfg.MaxConcurrentRuns, func() {
		req.env.log.With(runlog.ComponentLock).Notice(runlog.EventQueued, "queued (another vitest run is active for this repo)")
	})
	if err != nil {
		// The semaphore only limits load: without it the run goes on.
		req.env.log.With(runlog.ComponentLock).Warn(runlog.EventCacheWriteFailed,
			"could not take a run slot; running without one", runlog.AttrError, err)
	}
	req.env.trace.AddPhase(runlog.PhaseLockWait, time.Since(slotStart))
	defer req.env.releaseGuard(semGuard)

	runDir, covDir, err := createRunTempDirs(req.env.store.RuntimeDir())
	if err != nil {
		return vitestProcessResult{exitCode: 1}, notStarted(err)
	}
	reportPath := filepath.Join(runDir, "report.json")
	onlyFiles := filepath.Join(runDir, "only.json")
	if err := writeFileList(onlyFiles, req.toRun); err != nil {
		return vitestProcessResult{runDir: runDir, exitCode: 1}, notStarted(err)
	}
	cmd := buildVitestCmd(vitestCmdRequest{
		env: req.env, parsed: req.parsed, rt: rt, toRun: req.toRun, onlyFiles: onlyFiles,
		covDir: covDir, reportPath: reportPath, opts: req.opts, related: req.related,
	})

	start := time.Now()
	exitCode, err := readExitCode(runInProcessGroup(ctx, cmd))
	wallMs := time.Since(start).Milliseconds()
	req.env.trace.AddPhase(runlog.PhaseRun, time.Since(start))
	if err == nil {
		req.env.trace.SetVitestExit(exitCode)
	}
	req.env.logPhase(runlog.PhaseRun, time.Since(start), fmt.Sprintf("%d files, exit %d", len(req.toRun), exitCode))
	res := vitestProcessResult{
		runDir: runDir, covDir: covDir, reportPath: reportPath, exitCode: exitCode, wallMs: wallMs,
	}
	if err != nil {
		err = fmt.Errorf("execute vitest: %w", err)
		if cmd.Process == nil && ctx.Err() == nil {
			err = notStarted(err)
		}
		return res, err
	}
	if ctx.Err() != nil {
		res.exitCode = exitCodeInterrupted
		return res, errRunInterrupted
	}
	return res, nil
}

func createRunTempDirs(runtimeDir string) (runDir, covDir string, err error) {
	runDir, err = os.MkdirTemp(runtimeDir, "run-*")
	if err != nil {
		return "", "", fmt.Errorf("create run temp dir: %w", err)
	}
	covDir = filepath.Join(runDir, "cov")
	if err := os.MkdirAll(covDir, 0o700); err != nil {
		_ = os.RemoveAll(runDir)
		return "", "", fmt.Errorf("create coverage temp dir: %w", err)
	}
	return runDir, covDir, nil
}

func buildVitestCmd(req vitestCmdRequest) *exec.Cmd {
	args := []string{"run", "--config", req.rt.wrapperConfig}
	args = append(args, rootArgs(req.env.proj)...)
	args = append(args, req.parsed.ForwardFlags...)
	// Without a cap in testcache.json the worker count is left to Vitest and the project's own
	// config: a run that misses the cache must not be slower than plain Vitest.
	if limit := req.env.cfg.MaxWorkers; limit > 0 && !req.parsed.HasMaxWorkers {
		args = append(args, "--maxWorkers="+strconv.Itoa(maxInt(minInt(len(req.toRun), limit), 1)))
	}
	if req.parsed.HasReporter {
		args = append(args, "--reporter="+req.rt.reporter)
	}

	cmd := exec.Command(req.env.proj.VitestBin, args...)
	// The caller's directory, so process.cwd() in a test is what it is without tc.
	cmd.Dir = req.env.proj.RunDir
	cmd.Stdout = req.opts.Stdout
	cmd.Stderr = req.opts.Stderr
	cmd.Stdin = os.Stdin
	cmd.Env = append(buildChildEnv(),
		"TESTCACHE_PROJECT_ROOT="+req.env.proj.ProjectRoot,
		"TESTCACHE_REPO_ROOT="+req.env.proj.RepoRoot,
		"TESTCACHE_RUNTIME_DIR="+req.env.store.RuntimeDir(),
		"TESTCACHE_VITE_ENTRY="+req.env.proj.ViteEntry,
		"TESTCACHE_VITEST_CONFIG_ENTRY="+req.env.proj.VitestConfigEntry,
		"TESTCACHE_BASE_CONFIG="+req.env.proj.BaseConfigFile,
		"TESTCACHE_VITE_MODE="+req.parsed.Mode,
		"TESTCACHE_VITEST_VERSION="+req.env.proj.VitestVersion,
		"TESTCACHE_SETUP_FILE="+req.rt.coverageSetup,
		"TESTCACHE_REPORTER_FILE="+req.rt.reporter,
		"TESTCACHE_PASS_REPORTER_CLI="+boolFlag(req.parsed.HasReporter),
		"TESTCACHE_COVERAGE_DIR="+req.covDir,
		"TESTCACHE_REPORT_FILE="+req.reportPath,
		"TESTCACHE_EVENTS_FILE="+filepath.Join(filepath.Dir(req.reportPath), scriptEventsFile),
		"TESTCACHE_ONLY_FILES="+req.onlyFiles,
		"TESTCACHE_RUN_START_MS="+strconv.FormatInt(time.Now().UnixMilli(), 10),
	)
	if req.env.cfg.PartialReports {
		cmd.Env = append(cmd.Env, "TESTCACHE_PARTIAL_REPORTS=1")
	}
	if files := req.env.cfg.TrackJSONFiles; len(files) > 0 {
		list, _ := json.Marshal(files)
		cmd.Env = append(cmd.Env, "TESTCACHE_TRACK_JSON="+string(list))
	}
	if req.related != nil {
		// wrapper.config.mjs sets test.related from it, so Vitest itself decides which of the
		// given files import a source.
		sources, _ := json.Marshal(req.related.sources)
		cmd.Env = append(cmd.Env, "TESTCACHE_RELATED="+string(sources))
	}
	return cmd
}

func materializeAssets(runtimeDir string) (runtimeFiles, error) {
	if err := os.MkdirAll(runtimeDir, 0o700); err != nil {
		return runtimeFiles{}, fmt.Errorf("create runtime dir: %w", err)
	}
	if err := materializeHookAssets(runtimeDir); err != nil {
		return runtimeFiles{}, err
	}
	specs := []struct {
		embedPath string
		outName   string
	}{
		{"assets/wrapper.config.mjs", "wrapper.config.mjs"},
		{"assets/coverage-setup.mjs", "coverage-setup.mjs"},
		{"assets/tc-reporter.mjs", "tc-reporter.mjs"},
		{"assets/worker-hooks.cjs", "worker-hooks.cjs"},
	}
	var out [4]string
	for i, s := range specs {
		dst, err := materializeAsset(runtimeDir, s.embedPath, s.outName)
		if err != nil {
			return runtimeFiles{}, err
		}
		out[i] = dst
	}
	return runtimeFiles{
		wrapperConfig: out[0],
		coverageSetup: out[1],
		reporter:      out[2],
	}, nil
}

// materializeAsset writes one embedded script into the runtime directory, unless it is there.
func materializeAsset(runtimeDir, embedPath, outName string) (string, error) {
	data, err := embeddedAssets.ReadFile(embedPath)
	if err != nil {
		return "", fmt.Errorf("read embedded %s: %w", embedPath, err)
	}
	if err := os.MkdirAll(runtimeDir, 0o700); err != nil {
		return "", fmt.Errorf("create runtime dir: %w", err)
	}
	dst := filepath.Join(runtimeDir, outName)
	if existing, err := os.ReadFile(dst); err != nil || !bytes.Equal(existing, data) {
		if err := cache.WriteFileAtomic(dst, data, 0o600); err != nil {
			return "", fmt.Errorf("write %s: %w", dst, err)
		}
	}
	return dst, nil
}

// writeFileList lists the files of a run for the wrapper config. A variable could not: a
// large suite would not fit in the environment.
func writeFileList(path string, files []string) error {
	data, err := json.Marshal(files)
	if err != nil {
		return fmt.Errorf("encode the files to run: %w", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("write the files to run: %w", err)
	}
	return nil
}

func boolFlag(v bool) string {
	if v {
		return "1"
	}
	return "0"
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
