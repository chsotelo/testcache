package vitest

import (
	"crypto/sha256"
	"encoding/hex"

	"github.com/chsotelo/testcache/internal/lock"
	"github.com/chsotelo/testcache/internal/runlog"
)

// Marking the cache as in use and releasing the locks of a run.

func releaseAll(guards []*lock.Guard) {
	for _, g := range guards {
		if g != nil {
			// Closing the lock file is what frees the lock: an error here leaves nothing held.
			_ = g.Release()
		}
	}
}

// openCache marks the repository's cache as in use, so tc clean does not delete it under
// the run, and drops what earlier cache formats left behind. The guard may be nil.
func (e *runEnv) openCache() *lock.Guard {
	guard, err := e.store.HoldForRun()
	if err != nil {
		e.log.With(runlog.ComponentLock).Debug(runlog.EventCacheWriteFailed, "could not mark the cache as in use", runlog.AttrError, err)
	}
	e.store.SweepOldFormats()
	return guard
}

// releaseGuard frees one lock, reporting a failure with TC_VERBOSE.
func (e *runEnv) releaseGuard(g *lock.Guard) {
	if err := g.Release(); err != nil {
		e.log.With(runlog.ComponentLock).Debug(runlog.EventLockReleaseFailed, "could not release a lock", runlog.AttrError, err)
	}
}

func hashPathHex(p string) string {
	sum := sha256.Sum256([]byte(p))
	return hex.EncodeToString(sum[:12])
}
