package vitest

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/chsotelo/testcache/internal/cache"
	"github.com/chsotelo/testcache/internal/lock"
)

func keyLockPath(env *runEnv, key string) string {
	return filepath.Join(env.store.LocksDir(), "key-"+key+".lock")
}

func mustLock(t *testing.T, path string) *lock.Guard {
	t.Helper()
	g, err := lock.Acquire(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// lockedStates picks three states whose old keys are in ascending order and whose new keys
// put the third before the second, which is where keeping the old order deadlocks.
func lockedStates(t *testing.T, env *runEnv, root string, record cache.ConfigInputs) (states []*targetState, newKeys []string) {
	t.Helper()
	after := *env
	after.cfgInputs = &record
	if err := after.loadBaseInputs(); err != nil {
		t.Fatal(err)
	}
	var all []*targetState
	rekeyed := map[*targetState]string{}
	for i := range 24 {
		st := env.stateFor(t, root, fmt.Sprintf("f%02d.test.ts", i), fmt.Sprint(i))
		rekeyed[st] = computeTargetBaseKey(&after, ParsedArgs{}, baseKeyTarget{absPath: st.absPath, fileHash: st.fileHash})
		all = append(all, st)
	}
	for _, a := range all {
		for _, b := range all {
			for _, c := range all {
				if a.baseKey < b.baseKey && b.baseKey < c.baseKey && rekeyed[c] < rekeyed[b] {
					return []*targetState{a, b, c}, []string{rekeyed[a], rekeyed[b], rekeyed[c]}
				}
			}
		}
	}
	t.Fatal("no suitable states")
	return nil, nil
}

// A run that waited learns new keys. It must give up what it holds and lock in the order of
// the new keys, or it and a run started with them can each hold what the other wants.
func TestKeyLocksDoNotDeadlockAfterRekeying(t *testing.T) {
	t.Setenv("TC_REKEY_VAR", "1")
	env, root := unitEnv(t)
	record := cache.ConfigInputs{Key: env.cfgInputsKey, EnvKeys: []string{"TC_REKEY_VAR"}}
	record.FormatVersion = cache.FormatVersion
	states, newKeys := lockedStates(t, env, root, record)

	first := mustLock(t, keyLockPath(env, states[0].baseKey))
	other := mustLock(t, keyLockPath(env, newKeys[2]))
	done := make(chan int, 1)
	go func() {
		guards, missed, _ := New().lockAndRecheck(executionPlan{env: env, misses: states})
		releaseAll(guards)
		done <- len(missed)
	}()
	time.Sleep(300 * time.Millisecond)
	if err := env.store.SaveConfigInputs(record); err != nil {
		t.Fatal(err)
	}
	_ = first.Release()
	time.Sleep(300 * time.Millisecond)

	got := make(chan *lock.Guard, 1)
	go func() {
		g, err := lock.Acquire(keyLockPath(env, newKeys[1]), nil)
		if err != nil {
			t.Error(err)
		}
		got <- g
	}()
	select {
	case g := <-got:
		_ = g.Release()
		_ = other.Release()
	case <-time.After(5 * time.Second):
		_ = other.Release()
		t.Fatal("deadlock: the run holds a lock while waiting for one that sorts before it")
	}
	select {
	case n := <-done:
		if n != len(states) {
			t.Fatalf("missed = %d, want %d", n, len(states))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("lockAndRecheck did not return")
	}
}

func manyStates(t *testing.T, env *runEnv, root string, n int) []*targetState {
	t.Helper()
	states := make([]*targetState, n)
	for i := range states {
		states[i] = env.stateFor(t, root, fmt.Sprintf("f%03d.test.ts", i), fmt.Sprint(i))
	}
	return states
}

func TestKeyLocksDoNotExhaustDescriptors(t *testing.T) {
	env, root := unitEnv(t)
	states := manyStates(t, env, root, 300)
	var limit syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &limit); err != nil {
		t.Fatal(err)
	}
	low := limit
	low.Cur = 120
	if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &low); err != nil {
		t.Skipf("cannot lower the descriptor limit: %v", err)
	}
	t.Cleanup(func() { _ = syscall.Setrlimit(syscall.RLIMIT_NOFILE, &limit) })

	guards, missed, _ := New().lockAndRecheck(executionPlan{env: env, misses: states})
	defer releaseAll(guards)
	if len(missed) != len(states) || len(guards) == 0 || len(guards) > int(low.Cur)/4 {
		t.Fatalf("missed=%d guards=%d", len(missed), len(guards))
	}
	f, err := os.Open(states[0].absPath)
	if err != nil {
		t.Fatalf("no descriptors left for the run: %v", err)
	}
	_ = f.Close()
}

func TestRunGoesOnWhenLocksCannotBeTaken(t *testing.T) {
	env, root := unitEnv(t)
	states := manyStates(t, env, root, 3)
	// A file where the lock directory belongs: no lock can be created.
	if err := os.MkdirAll(env.store.RepoDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(env.store.LocksDir(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	guards, missed, _ := New().lockAndRecheck(executionPlan{env: env, misses: states})
	if len(guards) != 0 || len(missed) != len(states) {
		t.Fatalf("guards=%d missed=%d", len(guards), len(missed))
	}
}

func TestQuarantineHoldsBackNamedProjects(t *testing.T) {
	env, root := unitEnv(t)
	st := env.stateFor(t, root, "a.test.ts", "x")
	st.project = projectIdentity{name: "unit"}
	other := *st
	other.project = projectIdentity{name: "e2e"}
	if err := quarantineStaleTest(quarantineRequest{env: env, st: st}); err != nil {
		t.Fatal(err)
	}
	// The next process reads the list from disk.
	env.quarantine = loadQuarantineIndex(env.store)
	partitionHits(env, []*targetState{st, &other}, partitionOptions{noCache: true})
	if !st.quarantined || other.quarantined {
		t.Fatalf("quarantined: unit=%v e2e=%v", st.quarantined, other.quarantined)
	}
}

func TestUnreadableQuarantineHoldsEverythingBack(t *testing.T) {
	env, root := unitEnv(t)
	st := env.stateFor(t, root, "a.test.ts", "x")
	// A directory where the list belongs cannot be read.
	if err := os.MkdirAll(filepath.Join(env.store.RepoDir, "quarantined.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	env.quarantine = loadQuarantineIndex(env.store)
	partitionHits(env, []*targetState{st}, partitionOptions{})
	if !st.quarantined {
		t.Fatal("a file was taken from the cache with the quarantine list unreadable")
	}
}
