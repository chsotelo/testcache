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
	deps, globs := env.hashKnownInputs(st)
	if st.variant != nil {
		variantDeps, _ := env.hashDepPaths(st.variant.Deps)
		deps = append(deps, variantDeps...)
	}
	for _, d := range deps {
		w.rememberHash(inputDep, d.Path, d.Hash)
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

// changedRecently reports a file or directory that changed during the run or just before it.
// The change time, not the modification time: a file moved or copied over another keeps an
// old modification time, and one dated in the future would never be cached.
func (w *runWindow) changedRecently(info os.FileInfo) bool {
	changed := cache.ChangeTime(info)
	// Zero means the system does not tell: the file may have changed.
	return changed.IsZero() || !changed.Before(w.start.Add(-freshInputMargin))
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
	switch {
	case err == nil && w.changedRecently(info):
		return fmt.Sprintf("modified during the run or less than %s before it: %s",
			freshInputMargin, displayDepPath(env, dep.Path))
	case isAbsentError(err) && w.wasPresent(abs):
		return fmt.Sprintf("removed during the run: %s", displayDepPath(env, dep.Path))
	}
	return ""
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
	for _, pf := range env.proj.ProjectFiles {
		if reason := w.rejectFile(env, inputProjectFile, pf); reason != "" {
			return reason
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
		if reason := w.rejectFile(env, inputDep, d); reason != "" {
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
