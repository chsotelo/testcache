package vitest

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"time"

	"github.com/chsotelo/testcache/internal/cache"
	"github.com/chsotelo/testcache/internal/fingerprint"
	"github.com/chsotelo/testcache/internal/runlog"
)

// Storing the pass of one test file: what it is keyed on and its explain record.

type saveModuleRequest struct {
	env       *runEnv
	parsed    ParsedArgs
	st        *targetState
	mod       reportModule
	covDir    string
	globIndex *importGlobIndex
	facts     *moduleFactsIndex
	startupMs int64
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
	// loadOnly are the modules it loaded without using them, sorted.
	loadOnly []string
	// present are the paths the test found on disk that were there before the run (absolute).
	present []string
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
	if len(depRes.loadOnly) > 0 {
		id, err := req.env.store.SaveLoadSet(depRes.loadOnly)
		if err != nil {
			return false, err
		}
		depRes.deps = append(depRes.deps, fingerprint.JoinDep(id, fingerprint.DepLoadSet))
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
	req.env.saveLoadSnapshots(depHashes)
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

// unreadableInputReason names the input whose content could not be read. Without it the pass
// was dropped in silence and explain kept answering "first run".
func (e *runEnv) unreadableInputReason(depRes moduleDepsResult) string {
	for _, rel := range depRes.deps {
		if _, err := e.hashDep(rel); err != nil {
			name := depFile(rel)
			if _, kind := fingerprint.SplitDep(rel); kind == fingerprint.DepLoadSet {
				name = "a module it loads"
			}
			return fmt.Sprintf("could not read a file the test depends on: %s (%v)", name, rootCause(err))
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
	if pathErr, ok := errors.AsType[*fs.PathError](err); ok {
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
	workers := req.mod.Workers
	if req.env.cfg.MaxWorkers > 0 && !req.parsed.HasMaxWorkers {
		// tc capped the workers to the files of this run: not what plain Vitest would use.
		workers = 0
	}
	if err := req.env.store.SaveEntry(cache.Entry{
		BaseKey:      req.st.baseKey,
		FullKey:      in.fullKey,
		Runner:       string(pkgVitest),
		TestFile:     req.st.relPath,
		Passed:       true,
		DurationMs:   req.mod.DurationMs,
		WorkerMs:     max(req.mod.WorkerMs, 1),
		StartupMs:    req.startupMs,
		Workers:      workers,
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
