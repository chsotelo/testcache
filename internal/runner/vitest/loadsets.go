package vitest

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/chsotelo/testcache/internal/cache"
	"github.com/chsotelo/testcache/internal/fingerprint"
	"github.com/chsotelo/testcache/internal/runlog"
)

// The modules a test loaded without using them are one dependency, `<list id>\x00loads`, so
// that records stay small. Its hash covers the load shape of every module of the list.

const (
	loadSetHashPrefix = "loads:"
	// maxNamedLoads bounds the modules explain names for one list.
	maxNamedLoads = 3
	shownLoadSet  = "the list of modules loaded without being used"
)

// loadSet returns the modules of a stored list.
func (e *runEnv) loadSet(id string) ([]string, error) {
	memo := e.memo()
	if paths, ok := memo.sets[id]; ok {
		return paths, nil
	}
	paths, err := e.store.LoadLoadSet(id)
	if err == nil {
		memo.sets[id] = paths
	}
	return paths, err
}

// loadHashes hashes the load shape of each module, once per run.
func (e *runEnv) loadHashes(paths []string) ([]cache.DepHash, error) {
	out := make([]cache.DepHash, 0, len(paths))
	for _, p := range paths {
		digest, err := e.hashDep(fingerprint.JoinDep(p, fingerprint.DepLoad))
		if err != nil {
			return nil, err
		}
		out = append(out, cache.DepHash{Path: p, Hash: digest})
	}
	return out, nil
}

func (e *runEnv) hashLoadSet(id string) (string, error) {
	paths, err := e.loadSet(id)
	if err != nil {
		return "", err
	}
	hashes, err := e.loadHashes(paths)
	if err != nil {
		return "", err
	}
	sum := sha256.New()
	for _, h := range hashes {
		fmt.Fprintf(sum, "%d:%s%s\n", len(h.Path), h.Path, h.Hash)
	}
	return loadSetHashPrefix + hex.EncodeToString(sum.Sum(nil)), nil
}

// depFiles lists the files a recorded dependency stands for, relative to the repository root.
func (e *runEnv) depFiles(dep string) []string {
	if id, kind := fingerprint.SplitDep(dep); kind == fingerprint.DepLoadSet {
		paths, _ := e.loadSet(id)
		return paths
	}
	return []string{depFile(dep)}
}

// loadSetDerived is derivedDeps for the modules of a list, once per run and list.
func (e *runEnv) loadSetDerived(id string) []string {
	memo := e.memo()
	if deps, ok := memo.derived[id]; ok {
		return deps
	}
	paths, err := e.loadSet(id)
	if err != nil {
		return nil
	}
	deps := e.derivedDeps(paths)
	memo.derived[id] = deps
	return deps
}

// saveLoadSnapshots keeps what each listed module hashed to, for explain.
func (e *runEnv) saveLoadSnapshots(deps []cache.DepHash) {
	for _, d := range deps {
		id, kind := fingerprint.SplitDep(d.Path)
		if kind != fingerprint.DepLoadSet {
			continue
		}
		paths, err := e.loadSet(id)
		if err != nil {
			continue
		}
		hashes, err := e.loadHashes(paths)
		if err == nil {
			err = e.store.SaveLoadSnapshot(strings.TrimPrefix(d.Hash, loadSetHashPrefix), hashes)
		}
		if err != nil {
			e.log.With(runlog.ComponentPersist).Warn(runlog.EventCacheWriteFailed,
				"could not save the hashes of the loaded modules", runlog.AttrError, err)
		}
	}
}

// touchLoadSets marks the lists a replayed pass stands on as used.
func (e *runEnv) touchLoadSets(st *targetState) {
	if st.variant == nil {
		return
	}
	for _, dep := range st.variant.Deps {
		if id, kind := fingerprint.SplitDep(dep); kind == fingerprint.DepLoadSet {
			e.store.TouchLoadSet(id)
		}
	}
}

// diffLoadSet names the modules of a list whose load shape is no longer what it was.
func diffLoadSet(env *runEnv, old cache.DepHash) []string {
	cur, err := env.hashDep(old.Path)
	if err == nil && cur == old.Hash {
		return nil
	}
	var reasons []string
	for _, m := range env.store.LoadLoadSnapshot(strings.TrimPrefix(old.Hash, loadSetHashPrefix)) {
		now, hashErr := env.hashDep(fingerprint.JoinDep(m.Path, fingerprint.DepLoad))
		shown := displayDepPath(env, m.Path)
		switch {
		case hashErr != nil:
			reasons = append(reasons, "dependency unreadable: "+shown+" (loaded but unused)")
		case now == m.Hash:
		case now == hashMissing:
			reasons = append(reasons, "missing file: "+shown+" (loaded but unused)")
		default:
			reasons = append(reasons, "loaded but unused module changed: "+shown+" (what runs when it is loaded)")
		}
	}
	sort.Strings(reasons)
	if n := len(reasons) - maxNamedLoads; n > 0 {
		reasons = append(slices.Clip(reasons[:maxNamedLoads]), fmt.Sprintf("and %d more loaded but unused modules", n))
	}
	switch {
	case len(reasons) > 0:
		return reasons
	case err != nil:
		return []string{shownLoadSet + " is missing"}
	default:
		return []string{"a module the test loads without using it changed"}
	}
}
