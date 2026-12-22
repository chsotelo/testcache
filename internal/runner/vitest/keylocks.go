package vitest

import (
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/chsotelo/testcache/internal/lock"
	"github.com/chsotelo/testcache/internal/runlog"
)

const (
	// maxHeldKeyLocks bounds the lock files a run keeps open, and a quarter of the file
	// descriptor limit bounds them further: the run and Vitest need the rest.
	maxHeldKeyLocks = 512
	// maxRekeys bounds how often a run starts locking over because other runs keep changing
	// what the keys are made of.
	maxRekeys = 8
)

// keyLocker takes the per-key locks of the missed files, so two runs do not execute the same
// file at once. The locks only spare duplicate work: a run that cannot take one goes on.
//
// Locks are always taken in the sorted order of the current keys, which is what keeps two
// runs from each waiting for a lock the other holds.
type keyLocker struct {
	env    *runEnv
	parsed ParsedArgs
	// states are all the missed pairs, re-keyed together.
	states []*targetState
	guards []*lock.Guard
	held   map[string]struct{}
	budget int
	rekeys int
	warned bool
}

func keyLockBudget() int {
	var limit syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &limit); err != nil {
		return 0
	}
	return int(min(limit.Cur/4, maxHeldKeyLocks))
}

// lockAndRecheck locks the missed files and moves to the hits the ones another run stored
// while this one waited.
func (r *Runner) lockAndRecheck(plan executionPlan) ([]*lock.Guard, []*targetState, []*targetState) {
	k := &keyLocker{
		env: plan.env, parsed: plan.parsed, states: slices.Clone(plan.misses),
		held: make(map[string]struct{}), budget: keyLockBudget(),
	}
	hits, pending := plan.hits, slices.Clone(plan.misses)
	for {
		slices.SortStableFunc(pending, func(a, b *targetState) int { return strings.Compare(a.baseKey, b.baseKey) })
		missed, found, rest := k.lockInOrder(pending)
		hits = append(hits, found...)
		if len(rest) == 0 {
			return k.guards, missed, hits
		}
		// The keys changed while waiting: give up every lock and take them in the new order.
		releaseAll(k.guards)
		k.guards, k.held = nil, make(map[string]struct{})
		pending = append(missed, rest...)
	}
}

// lockInOrder locks pending one by one. rest is what remains when the keys changed.
func (k *keyLocker) lockInOrder(pending []*targetState) (missed, found, rest []*targetState) {
	for i, st := range pending {
		guard, rekeyed := k.lock(st)
		if rekeyed {
			return missed, found, pending[i:]
		}
		if k.storedMeanwhile(st) {
			k.env.releaseGuard(guard)
			found = append(found, st)
			continue
		}
		k.keep(st, guard)
		missed = append(missed, st)
	}
	return missed, found, nil
}

func (k *keyLocker) storedMeanwhile(st *targetState) bool {
	return !st.revalidating && !st.quarantined && st.uncacheable == "" && k.env.lookupCachedEntry(st)
}

func (k *keyLocker) keep(st *targetState, guard *lock.Guard) {
	if guard == nil {
		return
	}
	if len(k.guards) >= k.budget {
		k.env.releaseGuard(guard)
		return
	}
	k.guards = append(k.guards, guard)
	k.held[st.baseKey] = struct{}{}
}

// lock takes the lock of one pair, or none when its key is already held or it cannot be
// taken. rekeyed means another run changed the keys meanwhile.
func (k *keyLocker) lock(st *targetState) (guard *lock.Guard, rekeyed bool) {
	if _, held := k.held[st.baseKey]; held || k.rekeys > maxRekeys {
		return nil, false
	}
	start := time.Now()
	guard, err := lock.Acquire(filepath.Join(k.env.store.LocksDir(), "key-"+st.baseKey+".lock"), func() {
		k.env.log.With(runlog.ComponentLock).Notice(runlog.EventQueued,
			"queued waiting for in-progress run of "+st.relPath, "file", st.relPath)
	})
	k.env.trace.AddPhase(runlog.PhaseLockWait, time.Since(start))
	if err != nil {
		if !k.warned {
			k.warned = true
			k.env.log.With(runlog.ComponentLock).Warn(runlog.EventCacheWriteFailed,
				"could not lock a test file; another run may execute it too", "file", st.relPath, runlog.AttrError, err)
		}
		return nil, false
	}
	// Reloaded even without a wait: a run that finished just before this lock was taken may
	// have recorded inputs this one has not read.
	if k.reload() {
		k.env.releaseGuard(guard)
		k.rekeys++
		return nil, true
	}
	return guard, false
}

// reload adopts what other runs recorded meanwhile: the files it quarantined, and
// main-process inputs that change the keys. It reports whether any key changed.
func (k *keyLocker) reload() bool {
	k.reloadQuarantine()
	before := make([]string, len(k.states))
	for i, st := range k.states {
		before[i] = st.baseKey
	}
	k.env.reloadConfigInputs(k.parsed, k.states)
	changed := false
	for i, st := range k.states {
		if st.baseKey == before[i] {
			continue
		}
		changed = true
		if st.revalidating {
			// The pass being checked was found under the old key.
			st.hit, st.variant, st.fullKey = nil, nil, ""
			st.revalidating = k.env.lookupCachedEntry(st)
		}
	}
	return changed
}

func (k *keyLocker) reloadQuarantine() {
	latest := loadQuarantineIndex(k.env.store)
	latest.unknown = latest.unknown || (k.env.quarantine != nil && k.env.quarantine.unknown)
	k.env.quarantine = latest
	for _, st := range k.states {
		if _, held := latest.lookupEntry(pairKey(k.env.proj.RepoRoot, st.project, st.absPath)); held {
			st.quarantined = true
		}
	}
}
