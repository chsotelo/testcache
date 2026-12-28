package vitest

import (
	"github.com/chsotelo/testcache/internal/cache"
	"github.com/chsotelo/testcache/internal/fingerprint"
)

// Finding the cache entry of a pair from the dependencies it recorded.

func (e *runEnv) lookupCachedEntry(st *targetState) bool {
	rec, err := e.store.LoadDeps(st.baseKey)
	if err != nil || rec == nil {
		return false
	}
	// The newest list first; an older one matches when another checkout or branch, whose
	// sources make the test execute other files, stored its result under it.
	for i, variant := range rec.Variants() {
		fullKey, ok := e.computeVariantKey(st.baseKey, variant)
		if !ok {
			continue
		}
		if i == 0 {
			st.fullKey = fullKey
		}
		if entry, err := e.store.LoadEntry(fullKey); err == nil && entry != nil {
			st.fullKey = fullKey
			st.hit = entry
			st.variant = &variant
			return true
		}
	}
	return false
}

func (e *runEnv) computeVariantKey(baseKey string, variant cache.DepVariant) (string, bool) {
	depHashes, ok := e.hashTestDeps(variant.Deps)
	if !ok {
		return "", false
	}
	globHashes, ok := e.hashGlobDeps(variant.Globs)
	if !ok {
		return "", false
	}
	return fingerprint.ComputeFullKeyWithInputs(fingerprint.FullKeyInputs{
		BaseKey: baseKey,
		Deps:    depHashes,
		Globs:   globHashes,
		Envs:    fingerprint.LookupEnvPairs(variant.EnvVars),
	}), true
}

func (e *runEnv) hashDepPaths(relPaths []string) ([]cache.DepHash, bool) {
	hashes := make([]cache.DepHash, 0, len(relPaths))
	for _, rel := range relPaths {
		digest, err := e.hashDep(rel)
		if err != nil {
			return nil, false
		}
		hashes = append(hashes, cache.DepHash{Path: rel, Hash: digest})
	}
	return hashes, true
}

// depFile is the file behind a recorded dependency, relative to the repository root.
func depFile(dep string) string {
	if rel, kind := fingerprint.SplitDep(dep); kind != fingerprint.DepPlain {
		return rel
	}
	rel, _, _ := fingerprint.SplitJSONReads(dep)
	return rel
}
