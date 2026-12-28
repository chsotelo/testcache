package vitest

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/chsotelo/testcache/internal/cache"
	"github.com/chsotelo/testcache/internal/runlog"
)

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

func persistRunResults(req persistResultsRequest) (int, error) {
	report, err := readReport(req.reportPath)
	if err != nil {
		return 0, err
	}

	batch := moduleBatch{
		req:       req,
		startupMs: runStartupMs(req.wallMs, report.Modules, configWorkers(report.Modules)),
		globIndex: indexImportGlobs(report.ImportGlobs),
		facts:     indexModuleFacts(report.ModuleFacts),
	}
	req.window.notePresent(report.Present)
	batch.decideRun(report)
	byPair, heldByPair := statesByPair(req.misses), statesByPair(req.held)

	saved := 0
	// A save error must not leave the pass of a file that fails later in the list: failures
	// go first, and an error never stops the loop.
	var saveErrs []error
	for _, mod := range failuresFirst(report.Modules) {
		abs := resolveRealPath(mod.TestPath)
		if held, isHeld := heldByPair[pairID(mod.ProjectName, abs)]; isHeld {
			// A cached pair Vitest ran again: its stored pass stays, unless it now fails.
			if !mod.Passed {
				handleFailedModule(req, held, mod)
			}
			continue
		}
		st, ok := byPair[pairID(mod.ProjectName, abs)]
		if !ok {
			st, ok = byPair[pairID("", abs)]
		}
		if !ok {
			// A file excluded by testcache.json: it ran, and its pass is never stored.
			req.env.traceUnstoredPass(mod.Passed)
			if mod.Passed {
				req.env.logUnstoredPass(relSlashPath(req.env.proj.ProjectRoot, abs), reasonExcludedByConfig)
			}
			continue
		}
		req.env.nameProject(st, mod.ProjectName, abs)
		cached, err := batch.persistModule(st, mod)
		if err != nil {
			saveErrs = append(saveErrs, fmt.Errorf("%s: %w", st.relPath, err))
			continue
		}
		if cached {
			saved++
		}
	}
	return saved, errors.Join(saveErrs...)
}

// decideRun sets why nothing of the run may be cached, and how tsc ran when type tests passed.
func (b *moduleBatch) decideRun(report reportPayload) {
	req := b.req
	b.runReason = refreshInputsAfterRun(req, report)
	if b.runReason == "" && hasRepeatedPair(report.Modules) {
		b.runReason = reasonRepeatedPair
	}
	if b.runReason == "" && report.UnhandledErrors > 0 {
		b.runReason = unhandledErrorsReason(report.UnhandledErrors, report.FirstUnhandledError)
	}
	if b.runReason == "" {
		b.runReason = unexplainedExitReason(req, report.Modules)
	}
	if b.runReason == "" && hasTypecheckPass(report.Modules) {
		b.typecheck = prepareTypecheck(req.env, report.Typecheck)
	}
}

// pairID identifies a (project, file) pair inside one run.
func pairID(project, absPath string) string {
	return project + "\x00" + absPath
}

func statesByPair(states []*targetState) map[string]*targetState {
	byPair := make(map[string]*targetState, len(states))
	for _, st := range states {
		byPair[pairID(st.project.name, st.absPath)] = st
	}
	return byPair
}

// nameProject gives a pair discovered without a project the one Vitest ran it in.
func (e *runEnv) nameProject(st *targetState, name, absPath string) {
	if st.project.name != "" || name == "" {
		return
	}
	if id, ok := e.projects.lookup(name); ok {
		st.project = id
		if !id.cacheable() {
			st.uncacheable = id.reason
		}
	} else {
		st.project.name = name
	}
	st.relPath = displayPath(printedPath(e.proj.ProjectRoot, st.project, absPath), st.project.name)
}

// failuresFirst returns a copy of mods with the ones that did not pass at the front.
func failuresFirst(mods []reportModule) []reportModule {
	out := slices.Clone(mods)
	slices.SortStableFunc(out, func(a, b reportModule) int {
		switch {
		case a.Passed == b.Passed:
			return 0
		case b.Passed:
			return -1
		}
		return 1
	})
	return out
}

// configWorkers is the maxWorkers the reporter saw, 0 when it saw none.
func configWorkers(mods []reportModule) int {
	for _, m := range mods {
		if m.Workers > 0 {
			return m.Workers
		}
	}
	return 0
}

// moduleBatch is what every module of one Vitest run shares while its results are stored.
type moduleBatch struct {
	req       persistResultsRequest
	startupMs int64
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
		startupMs: b.startupMs,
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
		ProjectFiles:  env.keyProjectFiles(st.project),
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
