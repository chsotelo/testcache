package lock

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Whoever removes a lock file holds it meanwhile. A waiter must not end up holding the
// removed file, which excludes nobody.
func TestAcquireRetriesWhenTheLockedFileWasRemoved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key-x.lock")
	first, err := Acquire(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	waiting := make(chan struct{})
	got := make(chan *Guard, 1)
	go func() {
		g, err := Acquire(path, func() { close(waiting) })
		if err != nil {
			t.Error(err)
		}
		got <- g
	}()
	<-waiting
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := first.Release(); err != nil {
		t.Fatal(err)
	}
	var second *Guard
	select {
	case second = <-got:
	case <-time.After(5 * time.Second):
		t.Fatal("waiter never got the lock")
	}
	defer func() { _ = second.Release() }()
	if _, free, err := TryAcquire(path); err != nil || free {
		t.Fatalf("the waiter's lock does not exclude a newcomer: free=%v err=%v", free, err)
	}
}

func TestSharedLocksExcludeOnlyExclusive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "active.lock")
	a, err := AcquireShared(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := AcquireShared(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, free, err := TryAcquire(path); err != nil || free {
		t.Fatalf("exclusive granted over shared holders: free=%v err=%v", free, err)
	}
	_ = a.Release()
	_ = b.Release()
	g, free, err := TryAcquire(path)
	if err != nil || !free {
		t.Fatalf("exclusive refused after release: free=%v err=%v", free, err)
	}
	_ = g.Release()
}
