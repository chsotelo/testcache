package vitest

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/chsotelo/testcache/internal/cache"
	"github.com/chsotelo/testcache/internal/fingerprint"
)

// freshInputMargin is how long before the run start an input must have last changed for its
// post-run hash to be trusted as the content the test saw (covers coarse timestamps). Only
// tests change it: a change time cannot be backdated, so they could not age their fixtures.
var freshInputMargin = 2 * time.Second

// freshInputMarginOverride is set with -ldflags -X by end-to-end tests, never in a release.
var freshInputMarginOverride string

func init() {
	if d, err := time.ParseDuration(freshInputMarginOverride); err == nil {
		freshInputMargin = d
	}
}

type inputKind string

const (
	inputProjectFile inputKind = "proj"
	inputDep         inputKind = "dep"
	inputGlob        inputKind = "glob"
)

// runWindow records when a Vitest run started and what every already-known input hashed to
// before it, so a pass is never stored under content the test did not see.
type runWindow struct {
	start  time.Time
	mu     sync.Mutex
	before map[string]string
	// present holds what notePresent was told.
	present map[string]struct{}
	// projectFiles and perProject are the project-level files there were before the run.
	projectFiles []cache.DepHash
	perProject   map[string][]cache.DepHash
	// cfgInputs and pre are what the keys of the run were computed from (see changedSince).
	cfgInputs *cache.ConfigInputs
	pre       map[*targetState]preRun
}

// preRun is the identity a pair had before the run, which may re-key it.
type preRun struct {
	baseKey string
	project projectIdentity
}

func openRunWindow(env *runEnv, misses []*targetState) *runWindow {
	win := &runWindow{
		start: time.Now(), before: make(map[string]string), present: make(map[string]struct{}),
		cfgInputs: env.cfgInputs, pre: make(map[*targetState]preRun),
		projectFiles: env.proj.ProjectFiles, perProject: make(map[string][]cache.DepHash),
	}
	for _, pf := range env.proj.ProjectFiles {
		win.rememberHash(inputProjectFile, pf.Path, pf.Hash)
	}
	for _, st := range misses {
		win.watch(env, st)
	}
	return win
}

// watch remembers what the known inputs of one pair hold before the run.
func (w *runWindow) watch(env *runEnv, st *targetState) {
	w.pre[st] = preRun{baseKey: st.baseKey, project: st.project}
	w.rememberHash(inputDep, relSlashPath(env.proj.RepoRoot, st.absPath), st.fileHash)
	w.watchProject(env, st.project)
	deps, globs := env.hashKnownInputs(st)
	if st.variant != nil {
		variantDeps, _ := env.hashDepPaths(st.variant.Deps)
		deps = append(deps, variantDeps...)
	}
	for _, d := range deps {
		w.rememberDep(env, d)
	}
	for _, g := range globs {
		w.rememberHash(inputGlob, describeGlobDep(g.GlobDep), g.Hash)
	}
}

func (w *runWindow) rememberHash(kind inputKind, id, hash string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.before[string(kind)+"\x00"+id] = hash
}

func (w *runWindow) lookupHash(kind inputKind, id string) (string, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	hash, ok := w.before[string(kind)+"\x00"+id]
	return hash, ok
}

// changedRecently reports a file or directory that changed during the run or just before it,
// and the margin that applied. The change time, not the modification time: a file moved or
// copied over another keeps an old modification time, and one dated in the future would never
// be cached.
func (w *runWindow) changedRecently(path string, info os.FileInfo) (bool, time.Duration) {
	now := time.Now()
	return judgeChange(changeFacts{
		changed: cache.ChangeTime(info),
		start:   w.start,
		fineFS:  func() bool { return keepsFineChangeTimes(path) },
		// Round(0) drops the monotonic reading, leaving the wall clock.
		clockStepped: clockStepped(now.Round(0).Sub(w.start.Round(0)), now.Sub(w.start)),
	}, freshInputMargin)
}

// watchProject remembers what one Vitest project's own files hold before the run.
func (w *runWindow) watchProject(env *runEnv, id projectIdentity) {
	if id.name == "" {
		return
	}
	files := env.projectInputHashes(id)
	for _, pf := range files {
		w.rememberHash(inputProjectFile, pf.Path, pf.Hash)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.perProject[id.name] = files
}

// rememberDep remembers one dependency and, for a list of loaded modules, each of them.
func (w *runWindow) rememberDep(env *runEnv, d cache.DepHash) {
	w.rememberHash(inputDep, d.Path, d.Hash)
	id, kind := fingerprint.SplitDep(d.Path)
	if kind != fingerprint.DepLoadSet {
		return
	}
	paths, err := env.loadSet(id)
	if err != nil {
		return
	}
	hashes, err := env.loadHashes(paths)
	if err != nil {
		return
	}
	for _, m := range hashes {
		w.rememberHash(inputDep, fingerprint.JoinDep(m.Path, fingerprint.DepLoad), m.Hash)
	}
}

// rejectDep is rejectFile for a recorded dependency, which may stand for a list of modules.
func (w *runWindow) rejectDep(env *runEnv, d cache.DepHash) string {
	id, kind := fingerprint.SplitDep(d.Path)
	if kind != fingerprint.DepLoadSet {
		return w.rejectFile(env, inputDep, d)
	}
	memo := env.memo()
	if reason, ok := memo.rejected[d.Path]; ok {
		return reason
	}
	reason := w.rejectLoadSet(env, id)
	memo.rejected[d.Path] = reason
	return reason
}

func (w *runWindow) rejectLoadSet(env *runEnv, id string) string {
	paths, err := env.loadSet(id)
	if err != nil {
		return "could not read " + shownLoadSet
	}
	hashes, err := env.loadHashes(paths)
	if err != nil {
		return "unreadable after the run: a module the test loads"
	}
	for _, m := range hashes {
		// Every module of the list was loaded, so it was there during the run.
		if m.Hash == hashMissing {
			return fmt.Sprintf("removed during the run: %s", displayDepPath(env, m.Path))
		}
		m.Path = fingerprint.JoinDep(m.Path, fingerprint.DepLoad)
		if reason := w.rejectFile(env, inputDep, m); reason != "" {
			return reason
		}
	}
	return ""
}

// hashKnownInputs hashes the deps and globs recorded by the test file's last passing run.
func (e *runEnv) hashKnownInputs(st *targetState) ([]cache.DepHash, []cache.GlobHash) {
	var paths []string
	var globs []cache.GlobDep
	if rec, _ := e.store.LoadDeps(st.baseKey); rec != nil {
		paths, globs = rec.Deps, rec.Globs
	} else if meta, _ := e.store.LoadTestMeta(pairKey(e.proj.RepoRoot, st.project, st.absPath)); meta != nil {
		for _, d := range meta.LastPassDeps {
			paths = append(paths, d.Path)
		}
		for _, g := range meta.LastPassGlobs {
			globs = append(globs, g.GlobDep)
		}
	}
	depHashes, _ := e.hashDepPaths(paths)
	globHashes, _ := e.hashGlobDeps(globs)
	return depHashes, globHashes
}

// rejectFile explains why the file behind dep must not back a cached pass, or returns "".
func (w *runWindow) rejectFile(env *runEnv, kind inputKind, dep cache.DepHash) string {
	prev, known := w.lookupHash(kind, dep.Path)
	if known && prev != dep.Hash {
		return fmt.Sprintf("changed during the run: %s", displayDepPath(env, dep.Path))
	}
	abs := filepath.Join(env.proj.RepoRoot, filepath.FromSlash(depFile(dep.Path)))
	info, err := os.Stat(abs)
	if err != nil && !isAbsentError(err) {
		return fmt.Sprintf("unreadable after the run: %s", displayDepPath(env, dep.Path))
	}
	// A link retargeted to an old file shows only in the change time of the link itself.
	link, linkErr := os.Lstat(abs)
	if linkErr == nil && link.Mode()&os.ModeSymlink != 0 {
		if reason := w.rejectRecent(env, abs, link, dep.Path); reason != "" {
			return reason
		}
	}
	if err == nil {
		return w.rejectRecent(env, abs, info, dep.Path)
	}
	if w.wasPresent(abs) {
		return fmt.Sprintf("removed during the run: %s", displayDepPath(env, dep.Path))
	}
	return ""
}

func (w *runWindow) rejectRecent(env *runEnv, abs string, info os.FileInfo, dep string) string {
	recent, margin := w.changedRecently(abs, info)
	if !recent {
		return ""
	}
	return fmt.Sprintf("modified during the run or less than %s before it: %s", margin, displayDepPath(env, dep))
}

// notePresent remembers paths the run read and that were there before it started. One that is
// gone afterwards was removed under the run; one the run made for itself is not among them.
func (w *runWindow) notePresent(paths []string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, p := range paths {
		w.present[p] = struct{}{}
	}
}

func (w *runWindow) wasPresent(abs string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, ok := w.present[abs]
	return ok
}

func isAbsentError(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// rejectProjectFiles checks the config, lockfile and other base-key files after the run.
func (w *runWindow) rejectProjectFiles(env *runEnv) string {
	return w.rejectProjectLevel(env, w.projectFiles, env.proj.ProjectFiles)
}

// rejectProjectInputs checks one Vitest project's own files after the run.
func (w *runWindow) rejectProjectInputs(env *runEnv, id projectIdentity) string {
	if id.name == "" {
		return ""
	}
	w.mu.Lock()
	before := w.perProject[id.name]
	w.mu.Unlock()
	return w.rejectProjectLevel(env, before, env.projectInputHashes(id))
}

// rejectProjectLevel checks the files there are now, and that none found before the run is
// gone: a deleted file is no longer listed, yet the test may have run with it.
func (w *runWindow) rejectProjectLevel(env *runEnv, before, now []cache.DepHash) string {
	for _, pf := range now {
		if reason := w.rejectFile(env, inputProjectFile, pf); reason != "" {
			return reason
		}
	}
	for _, pf := range before {
		if pf.Hash == hashMissing {
			continue
		}
		if _, err := os.Stat(joinRepoPath(env.proj.RepoRoot, pf.Path)); isAbsentError(err) {
			return fmt.Sprintf("removed during the run: %s", displayDepPath(env, pf.Path))
		}
	}
	return ""
}

type moduleInputs struct {
	st    *targetState
	deps  []cache.DepHash
	globs []cache.GlobHash
	// modules names the deps the test loaded as code: each existed while it ran.
	modules map[string]struct{}
}

// rejectModule checks the test file, its deps and its globs after the run.
func (w *runWindow) rejectModule(env *runEnv, in moduleInputs) string {
	if reason := w.rejectProjectInputs(env, in.st.project); reason != "" {
		return reason
	}
	relTest := relSlashPath(env.proj.RepoRoot, in.st.absPath)
	testHash, err := env.hasher.HashDependency(in.st.absPath)
	if err != nil {
		return fmt.Sprintf("unreadable after the run: %s", displayDepPath(env, relTest))
	}
	if reason := w.rejectFile(env, inputDep, cache.DepHash{Path: relTest, Hash: testHash}); reason != "" {
		return reason
	}
	for _, d := range in.deps {
		if _, loaded := in.modules[d.Path]; loaded && d.Hash == hashMissing {
			return fmt.Sprintf("removed during the run: %s", displayDepPath(env, d.Path))
		}
		if reason := w.rejectDep(env, d); reason != "" {
			return reason
		}
	}
	for _, g := range in.globs {
		if prev, ok := w.lookupHash(inputGlob, describeGlobDep(g.GlobDep)); ok && prev != g.Hash {
			return fmt.Sprintf("glob changed during the run: %s", g.Glob)
		}
	}
	return ""
}

func describeGlobDep(g cache.GlobDep) string {
	return fmt.Sprintf("%s\x00%s\x00%s\x00%t\x00%t\x00%s", g.Importer, g.Glob, g.BaseDir, g.Exhaustive, g.HasQuery, g.Query)
}

// reloadGitState makes later hashes read the working tree as it is now, not as it was at startup.
func (e *runEnv) reloadGitState() {
	e.hasher = e.hasher.WithGitState(fingerprint.LoadGitState(e.proj.RepoRoot))
}
