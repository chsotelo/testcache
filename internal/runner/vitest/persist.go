package vitest

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/chsotelo/testcache/internal/cache"
	"github.com/chsotelo/testcache/internal/fingerprint"
	"github.com/chsotelo/testcache/internal/runlog"
)

type coverageFile struct {
	TestPath      string   `json:"testPath"`
	HasCoverage   *bool    `json:"hasCoverage,omitempty"`
	ExecutedFiles []string `json:"executedFiles"`
	LoadedFiles   []string `json:"loadedFiles,omitempty"`
	FsReads       []string `json:"fsReads,omitempty"`
	FsExists      []string `json:"fsExists,omitempty"`
	FsModes       []string `json:"fsModes,omitempty"`
	FsLists       []string `json:"fsLists,omitempty"`
	FsTrees       []string `json:"fsTrees,omitempty"`
	FsLinks       []string `json:"fsLinks,omitempty"`
	// FsPresent are the paths among the ones above that were there before the run.
	FsPresent         []string `json:"fsPresent,omitempty"`
	EnvReads          []string `json:"envReads,omitempty"`
	UncacheableReason string   `json:"uncacheableReason,omitempty"`
	// JSONReads maps a tracked JSON file to the reads made of it (see fingerprint.JoinJSONReads),
	// or to jsonReadWhole when the worker could not or would not tell them apart.
	JSONReads map[string][]string `json:"jsonReads,omitempty"`
}

type reportPayload struct {
	Modules     []reportModule    `json:"modules"`
	Projects    []reportedProject `json:"projects,omitempty"`
	ImportGlobs json.RawMessage   `json:"importGlobs,omitempty"`
	MainInputs  *reportMainInputs `json:"mainInputs,omitempty"`
	// ModuleFacts maps a module to what its source statically implies (see module_facts.go).
	ModuleFacts       json.RawMessage `json:"moduleFacts,omitempty"`
	UncacheableReason string          `json:"uncacheableReason,omitempty"`
	NodeVersion       string          `json:"nodeVersion,omitempty"`
	// Present are the paths the main process read that were there before the run.
	Present []string `json:"present,omitempty"`
	// Typecheck is how Vitest ran tsc, for each project whose type tests ran.
	Typecheck []reportTypecheck `json:"typecheck,omitempty"`
	// UnhandledErrors counts the errors Vitest reported outside any test, which fail the run
	// while every file passes; FirstUnhandledError describes the first.
	UnhandledErrors     int    `json:"unhandledErrors,omitempty"`
	FirstUnhandledError string `json:"firstUnhandledError,omitempty"`
}

// reportMainInputs is what tc-reporter.mjs saw the Vite main process read (absolute paths).
type reportMainInputs struct {
	Files      []string            `json:"files"`
	EnvDir     string              `json:"envDir"`
	EnvKeys    []string            `json:"envKeys"`
	PerProject map[string][]string `json:"perProject,omitempty"`
}

type reportModule struct {
	TestPath      string   `json:"testPath"`
	ProjectName   string   `json:"projectName,omitempty"`
	RelativeID    string   `json:"relativeId"`
	Passed        bool     `json:"passed"`
	State         string   `json:"state"`
	DurationMs    int64    `json:"durationMs"`
	TestsTotal    int      `json:"testsTotal"`
	TestsPassed   int      `json:"testsPassed"`
	TestsFailed   int      `json:"testsFailed"`
	TestsSkipped  int      `json:"testsSkipped"`
	FailedTests   []string `json:"failedTests,omitempty"`
	Logs          []string `json:"logs"`
	StaticImports []string `json:"staticImports"`
	// UncacheableReason is set for a module the reporter knows tc cannot follow.
	UncacheableReason string `json:"uncacheableReason,omitempty"`
	// Typecheck marks a type test: tsc checked it, nothing ran it.
	Typecheck bool `json:"typecheck,omitempty"`
}

type persistResultsRequest struct {
	env        *runEnv
	parsed     ParsedArgs
	misses     []*targetState
	held       []*targetState
	covDir     string
	reportPath string
	wallMs     int64
	runCount   int
	// exitCode is Vitest's, and missing the number of files it was given and said nothing
	// about.
	exitCode int
	missing  int
	window   *runWindow
	stdout   io.Writer
	stderr   io.Writer
}

type saveModuleRequest struct {
	env       *runEnv
	parsed    ParsedArgs
	st        *targetState
	mod       reportModule
	covDir    string
	globIndex *importGlobIndex
	facts     *moduleFactsIndex
	shareMs   int64
	wallShare int64
	window    *runWindow
	stdout    io.Writer
	typecheck *typecheckRun
}

type moduleDepsResult struct {
	deps              []string
	globs             []cache.GlobDep
	envVars           []string
	uncacheableReason string
	fallback          bool
	// modules names the entries of deps that the test loaded as code.
	modules map[string]struct{}
	// present are the paths the test found on disk that were there before the run (absolute).
	present []string
}

func persistRunResults(req persistResultsRequest) (int, error) {
	data, err := os.ReadFile(req.reportPath)
	if err != nil {
		return 0, fmt.Errorf("read vitest report: %w", err)
	}
	var report reportPayload
	if err := json.Unmarshal(data, &report); err != nil {
		return 0, fmt.Errorf("parse vitest report: %w", err)
	}

	batch := moduleBatch{
		req:       req,
		shareMs:   req.wallMs / int64(maxInt(req.runCount, 1)),
		sumDurMs:  sumModuleDurations(report.Modules),
		globIndex: indexImportGlobs(report.ImportGlobs),
		facts:     indexModuleFacts(report.ModuleFacts),
	}
	req.window.notePresent(report.Present)
	batch.runReason = refreshInputsAfterRun(req, report)
	// refreshInputsAfterRun re-keys each pair with its resolved project, so the match below
	// sees the project name the reporter used.
	byPair := make(map[string]*targetState, len(req.misses))
	for _, st := range req.misses {
		byPair[st.project.name+"\x00"+st.absPath] = st
	}
	if batch.runReason == "" && hasRepeatedPair(report.Modules) {
		batch.runReason = reasonRepeatedPair
	}
	if batch.runReason == "" && report.UnhandledErrors > 0 {
		batch.runReason = unhandledErrorsReason(report.UnhandledErrors, report.FirstUnhandledError)
	}
	if batch.runReason == "" {
		batch.runReason = unexplainedExitReason(req, report.Modules)
	}
	if batch.runReason == "" && hasTypecheckPass(report.Modules) {
		batch.typecheck = prepareTypecheck(req.env, report.Typecheck)
	}
	saved := 0
	heldByPair := make(map[string]*targetState, len(req.held))
	for _, st := range req.held {
		heldByPair[st.project.name+"\x00"+st.absPath] = st
	}

	for _, mod := range report.Modules {
		abs := resolveRealPath(mod.TestPath)
		st, ok := byPair[mod.ProjectName+"\x00"+abs]
		if !ok {
			st, ok = byPair["\x00"+abs]
		}
		if held, isHeld := heldByPair[mod.ProjectName+"\x00"+abs]; isHeld {
			// A cached pair Vitest ran again: its stored pass stays, unless it now fails.
			if !mod.Passed {
				handleFailedModule(req, held, mod)
			}
			continue
		}
		if !ok {
			// A file excluded by testcache.json: it ran, and its pass is never stored.
			req.env.traceUnstoredPass(mod.Passed)
			if mod.Passed {
				req.env.logUnstoredPass(relSlashPath(req.env.proj.ProjectRoot, abs), reasonExcludedByConfig)
			}
			continue
		}
		if st.project.name == "" && mod.ProjectName != "" {
			if id, ok := req.env.projects.lookup(mod.ProjectName); ok {
				st.project = id
				if !id.cacheable() {
					st.uncacheable = id.reason
				}
			} else {
				st.project.name = mod.ProjectName
			}
			st.relPath = displayPath(printedPath(req.env.proj.ProjectRoot, st.project, abs), st.project.name)
		}
		cached, err := batch.persistModule(st, mod)
		if err != nil {
			return saved, err
		}
		if cached {
			saved++
		}
	}
	return saved, nil
}

func sumModuleDurations(mods []reportModule) int64 {
	var sum int64
	for _, m := range mods {
		sum += m.DurationMs
	}
	return sum
}

// wallShareOf splits the wall-clock time of the run between its files by their own test
// time: files run in parallel, so their durations add up to more than the run took.
func (b moduleBatch) wallShareOf(mod reportModule) int64 {
	if b.sumDurMs <= 0 {
		return b.shareMs
	}
	return b.req.wallMs * mod.DurationMs / b.sumDurMs
}

// moduleBatch is what every module of one Vitest run shares while its results are stored.
type moduleBatch struct {
	req       persistResultsRequest
	shareMs   int64
	sumDurMs  int64
	globIndex *importGlobIndex
	facts     *moduleFactsIndex
	// runReason is non-empty when nothing from this run may be cached.
	runReason string
	typecheck *typecheckRun
}

// persistModule stores the result of one test file and reports whether its pass was cached.
func (b moduleBatch) persistModule(st *targetState, mod reportModule) (bool, error) {
	req := b.req
	if !mod.Passed {
		handleFailedModule(req, st, mod)
		return false, nil
	}
	if st.quarantined {
		return false, nil
	}
	if reason := firstReason(b.runReason, st.uncacheable, mod.UncacheableReason); reason != "" {
		req.env.traceUnstoredPass(true)
		if err := saveUncacheablePassedMeta(req.env, req.parsed, st, reason); err != nil {
			req.env.logMetaFailure(st, err)
		}
		return false, nil
	}
	cached, err := savePassedModule(saveModuleRequest{
		env:       req.env,
		parsed:    req.parsed,
		st:        st,
		mod:       mod,
		covDir:    req.covDir,
		globIndex: b.globIndex,
		facts:     b.facts,
		shareMs:   b.shareMs,
		wallShare: b.wallShareOf(mod),
		window:    req.window,
		stdout:    req.stdout,
		typecheck: b.typecheck,
	})
	if err != nil {
		return false, err
	}
	req.env.traceUnstoredPass(!cached)
	return cached, nil
}

func firstReason(reasons ...string) string {
	for _, r := range reasons {
		if r != "" {
			return r
		}
	}
	return ""
}

func handleFailedModule(req persistResultsRequest, st *targetState, mod reportModule) {
	// A missed pair has a cached pass only when it is being revalidated or was held back.
	if st.hit != nil && st.hit.Passed {
		recordStaleFailure(staleFailure{
			env: req.env, parsed: req.parsed, window: req.window, st: st, failedTests: mod.FailedTests,
		})
	}
	if err := saveFailedModuleMeta(req.env, req.parsed, st, readUncacheableReason(req.covDir, st.project.name, st.absPath)); err != nil {
		req.env.logMetaFailure(st, err)
	}
}

// logMetaFailure reports a file whose explain record could not be written: only
// "tc explain" loses its reason.
func (e *runEnv) logMetaFailure(st *targetState, err error) {
	e.log.With(runlog.ComponentPersist).Warn(runlog.EventCacheWriteFailed,
		"could not save the explain record of "+st.relPath, "file", st.relPath, runlog.AttrError, err)
}

func savePassedModule(req saveModuleRequest) (bool, error) {
	depRes := req.moduleDeps()
	if depRes.uncacheableReason != "" {
		return false, saveUncacheablePassedMeta(req.env, req.parsed, req.st, depRes.uncacheableReason)
	}
	req.st.fallbackDeps = depRes.fallback
	if depRes.fallback {
		fmt.Fprintf(req.stdout, "tc: coverage data missing for %s; using static import graph fallback\n", req.st.relPath)
		req.env.log.With(runlog.ComponentPersist).Silent().Warn(runlog.EventStaticGraphFallback,
			"coverage data missing; keyed on the static import graph", "file", req.st.relPath)
	}
	depHashes, hashOK := req.env.hashTestDeps(depRes.deps)
	globHashes, globOK := req.env.hashGlobDeps(depRes.globs)
	if !hashOK || !globOK {
		return false, saveUncacheablePassedMeta(req.env, req.parsed, req.st, req.env.unreadableInputReason(depRes))
	}
	req.window.notePresent(depRes.present)
	if reason := req.window.rejectModule(req.env, moduleInputs{st: req.st, deps: depHashes, globs: globHashes, modules: depRes.modules}); reason != "" {
		return false, saveUncacheablePassedMeta(req.env, req.parsed, req.st, reason)
	}
	envPairs := fingerprint.LookupEnvPairs(depRes.envVars)
	fullKey := fingerprint.ComputeFullKeyWithInputs(fingerprint.FullKeyInputs{
		BaseKey: req.st.baseKey, Deps: depHashes, Globs: globHashes, Envs: envPairs,
	})
	if err := saveDepRecord(req, depRes); err != nil {
		return false, err
	}
	err := savePassedEntryAndMeta(savePassedMetaRequest{
		req: req, fullKey: fullKey, depHashes: depHashes, globHashes: globHashes, envPairs: envPairs,
	})
	return err == nil, err
}

// moduleDeps is what a passing file is keyed on: what tsc checked for a type test, what its
// worker recorded for any other test.
func (req saveModuleRequest) moduleDeps() moduleDepsResult {
	if req.mod.Typecheck {
		return req.typecheck.deps(req.env.proj.RepoRoot, req.st.absPath)
	}
	return loadModuleDeps(loadModuleDepsRequest{
		paths:         req.env.realPaths(),
		repoRoot:      req.env.proj.RepoRoot,
		absTestPath:   req.st.absPath,
		projectName:   req.st.project.name,
		covDir:        req.covDir,
		staticImports: req.mod.StaticImports,
		globIndex:     req.globIndex,
		facts:         req.facts,
	})
}

// unhandledErrorsReason explains a run that nothing is stored from: Vitest failed it on errors
// no test file owns (an unhandled rejection, a type error outside the type tests), and a
// replayed pass would hide them.
func unhandledErrorsReason(n int, first string) string {
	noun := "an unhandled error"
	if n > 1 {
		noun = fmt.Sprintf("%d unhandled errors", n)
	}
	if first == "" {
		return "the run reported " + noun + " outside any test"
	}
	return fmt.Sprintf("the run reported %s outside any test (%s)", noun, first)
}

// unexplainedExitReason refuses a run that failed although nothing in its report did: plain
// Vitest would fail again, and a replayed pass would not.
func unexplainedExitReason(req persistResultsRequest, modules []reportModule) string {
	if req.exitCode == 0 || req.missing > 0 {
		return ""
	}
	for _, mod := range modules {
		if !mod.Passed {
			return ""
		}
	}
	return fmt.Sprintf("Vitest exited with %d although every file passed", req.exitCode)
}

// unreadableInputReason names the input whose content could not be read. Without it the pass
// was dropped in silence and explain kept answering "first run".
func (e *runEnv) unreadableInputReason(depRes moduleDepsResult) string {
	for _, rel := range depRes.deps {
		if _, err := e.hashDep(rel); err != nil {
			return fmt.Sprintf("could not read a file the test depends on: %s (%v)", depFile(rel), rootCause(err))
		}
	}
	for _, g := range depRes.globs {
		if _, err := fingerprint.HashGlob(e.proj.RepoRoot, g, e.hasher); err != nil {
			return fmt.Sprintf("could not list what import.meta.glob(%q) matches in %s (%v)", g.Glob, g.BaseDir, rootCause(err))
		}
	}
	return "could not read the files the test depends on"
}

// rootCause is the system's own message ("permission denied"), without the absolute path the
// wrapping errors repeat.
func rootCause(err error) error {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return pathErr.Err
	}
	return err
}

func saveDepRecord(req saveModuleRequest, depRes moduleDepsResult) error {
	return req.env.store.SaveDeps(cache.DepRecord{
		BaseKey:      req.st.baseKey,
		TestFile:     pairKey(req.env.proj.RepoRoot, req.st.project, req.st.absPath),
		Deps:         depRes.deps,
		Globs:        depRes.globs,
		EnvVars:      depRes.envVars,
		FallbackDeps: depRes.fallback,
		UpdatedAt:    time.Now().UTC().Format(time.RFC3339),
	})
}

type savePassedMetaRequest struct {
	req        saveModuleRequest
	fullKey    string
	depHashes  []cache.DepHash
	globHashes []cache.GlobHash
	envPairs   []fingerprint.EnvPair
}

func savePassedEntryAndMeta(in savePassedMetaRequest) error {
	req := in.req
	dur := maxInt64(req.mod.DurationMs, req.shareMs)
	if err := req.env.store.SaveEntry(cache.Entry{
		BaseKey:      req.st.baseKey,
		FullKey:      in.fullKey,
		Runner:       string(pkgVitest),
		TestFile:     req.st.relPath,
		Passed:       true,
		DurationMs:   dur,
		WallShareMs:  req.wallShare,
		TestsPassed:  req.mod.TestsPassed,
		TestsFailed:  req.mod.TestsFailed,
		TestsSkipped: req.mod.TestsSkipped,
		TestsTotal:   req.mod.TestsTotal,
		Output:       formatCapturedLogs(req.mod.Logs),
		FallbackDeps: req.st.fallbackDeps,
		Deps:         in.depHashes,
		CreatedAt:    time.Now().UTC(),
	}); err != nil {
		return err
	}
	meta := buildTestMeta(req.env, req.parsed, req.st, true)
	meta.FullKey = in.fullKey
	meta.LastPassFullKey = in.fullKey
	meta.LastPassDeps = in.depHashes
	meta.LastPassGlobs = in.globHashes
	meta.LastPassDynamicEnv = toEnvSnapshots(req.env.store, in.envPairs)
	return req.env.store.SaveTestMeta(meta)
}

// saveUncacheablePassedMeta records a pass that is not stored, and why: in the run log and in
// the explain record. Every path that drops a pass goes through here.
func saveUncacheablePassedMeta(env *runEnv, parsed ParsedArgs, st *targetState, reason string) error {
	env.logUnstoredPass(st.relPath, reason)
	meta := buildTestMeta(env, parsed, st, true)
	meta.UncacheableReason = reason
	return env.store.SaveTestMeta(meta)
}

// reasonExcludedByConfig is why a file listed in testcache.json "exclude" is never stored.
const reasonExcludedByConfig = "excluded by testcache.json"

// logUnstoredPass records a pass that was not stored. The reason is part of the message, so
// each reason is its own event, with the count of files and the first one as example.
func (e *runEnv) logUnstoredPass(file, reason string) {
	e.log.With(runlog.ComponentPersist).Info(runlog.EventUncacheablePass,
		"a passing file was not cached: "+reason, "file", file, "reason", reason)
}

func saveFailedModuleMeta(env *runEnv, parsed ParsedArgs, st *targetState, uncacheableReason string) error {
	meta := buildTestMeta(env, parsed, st, false)
	meta.UncacheableReason = uncacheableReason
	if prev, _ := env.store.LoadTestMeta(meta.TestFile); prev != nil {
		meta.LastPassFullKey = prev.LastPassFullKey
		meta.LastPassDeps = prev.LastPassDeps
		meta.LastPassGlobs = prev.LastPassGlobs
		meta.LastPassDynamicEnv = prev.LastPassDynamicEnv
	}
	return env.store.SaveTestMeta(meta)
}

func buildTestMeta(env *runEnv, parsed ParsedArgs, st *targetState, passed bool) cache.TestFileMeta {
	return cache.TestFileMeta{
		TestFile:      pairKey(env.proj.RepoRoot, st.project, st.absPath),
		BaseKey:       st.baseKey,
		Passed:        passed,
		UpdatedAt:     time.Now().UTC(),
		RunnerVersion: env.proj.VitestVersion,
		NodeVersion:   env.nodeVer,
		ConfigHash:    env.cfgHash,
		ProjectFiles:  env.proj.ProjectFiles,
		Args:          env.keyArgs(parsed),
		TestFileHash:  st.fileHash,
		AllowEnv:      toEnvSnapshots(env.store, env.envPairs),
	}
}

func formatCapturedLogs(logs []string) string {
	if len(logs) == 0 {
		return ""
	}
	var b strings.Builder
	for _, l := range logs {
		b.WriteString(l)
		if !strings.HasSuffix(l, "\n") {
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
