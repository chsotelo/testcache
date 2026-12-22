package vitest

import (
	"strings"

	"github.com/chsotelo/testcache/internal/cache"
	"github.com/chsotelo/testcache/internal/fingerprint"
)

// hasSecretValue reports whether key is a real environment variable. The other keys stand
// for what tc derives itself (the time zone, the list of variable names), which is no secret.
func hasSecretValue(key string) bool {
	return key != fingerprint.SystemTimezoneKey && key != fingerprint.EnvNamesKey &&
		!strings.HasPrefix(key, fingerprint.EnvNamesPrefixKey)
}

// toEnvSnapshots is what explain records keep of the environment: a keyed hash of each value,
// never the value.
func toEnvSnapshots(store *cache.Store, pairs []fingerprint.EnvPair) []cache.EnvSnapshot {
	if len(pairs) == 0 {
		return nil
	}
	out := make([]cache.EnvSnapshot, len(pairs))
	for i, p := range pairs {
		value := p.Value
		if p.Set && hasSecretValue(p.Key) {
			value = store.HashEnvValue(value)
		}
		out[i] = cache.EnvSnapshot{Key: p.Key, Value: value, Set: p.Set}
	}
	return out
}
