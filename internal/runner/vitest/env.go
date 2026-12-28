package vitest

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/chsotelo/testcache/internal/cache"
	"github.com/chsotelo/testcache/internal/config"
	"github.com/chsotelo/testcache/internal/fingerprint"
	"github.com/chsotelo/testcache/internal/runlog"
	"github.com/chsotelo/testcache/internal/runner"
)

type runEnv struct {
	store        *cache.Store
	fileCache    *cache.FileHashCache
	hasher       *fingerprint.Hasher
	cfg          config.Config
	cfgHash      string
	proj         ProjectInfo
	baseCacheDir string
	node         nodeVersionInfo
	nodeVer      string
	nodeUncached bool
	mode         string
	cfgInputsKey string
	cfgInputs    *cache.ConfigInputs
	// launcher identifies a node_modules/.bin/vitest that is not the package's own file.
	launcher   string
	discovery  *discoveryMemo
	envPairs   []fingerprint.EnvPair
	quarantine *quarantineIndex
	// log reports what happens during the run; see runlog.Logger.
	log *runlog.Logger
	// projects describes the Vitest projects the last run resolved. Zero value means the
	// config declares none, and every key stays what a suite without projects computes.
	projects projectScope
	// projectMemo holds projectInputHashes results for the current project files.
	projectMemo map[string][]cache.DepHash
	// trace is nil unless the caller keeps a run log; its methods accept a nil receiver.
	trace *runlog.Trace
	// runMemo is created by memo on the first dependency hashed.
	runMemo *runMemo
}

// realPaths is part of the run memo: where a symlink led before Vitest ran says nothing
// about where it leads after.
func (e *runEnv) realPaths() *realPaths {
	memo := e.memo()
	if memo.paths == nil {
		memo.paths = newRealPaths(e.proj.RepoRoot, e.store.RuntimeDir())
	}
	return memo.paths
}

// discoveryMemo remembers which discovery record this process used.
type discoveryMemo struct {
	key    string
	walked walkResult
	scope  *discoveryScope
	// filtered is the key of the list made with filters, when one was needed.
	filtered string
}

func (r *Runner) prepareEnv(workDir string, parsed ParsedArgs, allowNode bool, log *runlog.Logger) (*runEnv, error) {
	projRootHint := resolveProjRootHint(workDir, parsed.RootDir)
	repoRoot := fingerprint.FindRepoRoot(projRootHint)

	baseCacheDir, err := config.CacheBaseDir()
	if err != nil {
		return nil, err
	}
	store := cache.NewStore(baseCacheDir, repoRoot)
	store.Log = log.With(runlog.ComponentCache)
	fileCache, err := cache.LoadFileHashCache(filepath.Join(store.RepoDir, "filehashes.json"))
	if err != nil {
		return nil, err
	}
	gitState := fingerprint.LoadGitState(repoRoot)
	hasher := fingerprint.NewHasher(repoRoot, gitState, fileCache)

	proj, err := InspectProject(workDir, parsed)
	if err != nil {
		return nil, err
	}
	cfg, cfgHash, err := config.Load(proj.RepoRoot, proj.ProjectRoot)
	if err != nil {
		return nil, err
	}
	for _, warning := range cfg.Warnings {
		log.With(runlog.ComponentSetup).Warn(runlog.EventConfigWarning, warning)
	}
	configureHasher(hasher, cfg.NormalizeHash, log)
	node, err := resolveNodeVersion(nodeVersionRequest{baseCacheDir: baseCacheDir, projectRoot: proj.ProjectRoot, allowNode: allowNode})
	if err != nil {
		return nil, err
	}
	env := &runEnv{
		store:        store,
		fileCache:    fileCache,
		hasher:       hasher,
		cfg:          cfg,
		cfgHash:      cfgHash,
		proj:         proj,
		baseCacheDir: baseCacheDir,
		node:         node,
		nodeVer:      node.version,
		nodeUncached: node.uncached,
		mode:         parsed.Mode,
		quarantine:   loadQuarantineIndex(store),
		log:          log,
		launcher:     launcherIdentity(proj),
	}
	env.cfgInputsKey = env.inputsKey("")
	env.cfgInputs = store.LoadConfigInputs(env.cfgInputsKey)
	if err := env.loadBaseInputs(); err != nil {
		return nil, err
	}
	return env, nil
}

// loadBaseInputs hashes the project files and reads the env vars shared by every base key,
// including the ones the last run saw the Vite main process read (cfgInputs).
func (e *runEnv) loadBaseInputs() error {
	files, err := collectProjectFiles(projectFilesRequest{proj: e.proj, inputs: e.cfgInputs, hasher: e.hasher})
	if err != nil {
		return err
	}
	e.proj.ProjectFiles = files
	// A new map, not a cleared one: copies of the env share the old one.
	e.projectMemo = make(map[string][]cache.DepHash)
	envKeys := e.cfg.Env
	if e.cfgInputs != nil {
		envKeys = append(append([]string(nil), envKeys...), e.cfgInputs.EnvKeys...)
	}
	e.envPairs = fingerprint.CollectAllowlistedEnv(envKeys)
	e.restoreProjects()
	e.loadProjectInputs()
	return nil
}

// inputsKey identifies the recorded main-process inputs of a project of this config and mode,
// or of the whole run when project is empty.
func (e *runEnv) inputsKey(project string) string {
	return cache.ConfigInputsKey(relSlashPath(e.proj.RepoRoot, e.proj.ProjectRoot),
		relSlashPath(e.proj.RepoRoot, e.proj.BaseConfigFile), e.mode, project)
}

// loadProjectInputs reads the main-process files recorded for each Vitest project, so a key
// computed before the run already covers that project's own setup files.
func (e *runEnv) loadProjectInputs() {
	if !e.projects.active {
		return
	}
	for name, id := range e.projects.byName {
		rec := e.store.LoadConfigInputs(e.inputsKey(name))
		if rec == nil {
			continue
		}
		id.inputFiles = rec.Files
		e.projects.byName[name] = id
	}
}

func configureHasher(hasher *fingerprint.Hasher, normalizeHash bool, log *runlog.Logger) {
	var logFn func(string, ...any)
	if log.Verbose() {
		hashLog := log.With(runlog.ComponentHash)
		logFn = func(format string, args ...any) {
			hashLog.Debug(runlog.EventNormalizeFallback, fmt.Sprintf(format, args...))
		}
	}
	hasher.Configure(fingerprint.HasherOptions{
		NormalizeHash: normalizeHash,
		VerboseLog:    logFn,
	})
}

func resolveProjRootHint(workDir, rootDir string) string {
	hint := workDir
	if rootDir != "" {
		if filepath.IsAbs(rootDir) {
			hint = rootDir
		} else {
			hint = filepath.Join(workDir, rootDir)
		}
	}
	return resolveRealPath(hint)
}

// runLogger returns the logger of a run: the caller's, or one on its trace and stderr.
func runLogger(opts runner.RunOptions) *runlog.Logger {
	if opts.Log != nil {
		return opts.Log
	}
	return runlog.NewLogger(opts.Trace, opts.Stderr, config.IsVerbose())
}

// logPhase prints how long a phase took when TC_VERBOSE is set; the run log keeps the
// durations in phases_ms.
func (e *runEnv) logPhase(phase runlog.Phase, elapsed time.Duration, detail string) {
	e.log.With(runlog.ComponentRun).Debug(runlog.EventPhaseTiming,
		fmt.Sprintf("%s: %dms (%s)", phase, elapsed.Milliseconds(), detail))
}

// removeRunDir deletes the temporary directory of a Vitest run. A failure leaves it for
// tc gc, which removes stale run directories.
func (e *runEnv) removeRunDir(dir string) {
	if err := os.RemoveAll(dir); err != nil {
		e.log.With(runlog.ComponentRun).Debug(runlog.EventTempCleanupFailed,
			"could not remove the run directory", "dir", dir, runlog.AttrError, err)
	}
}
