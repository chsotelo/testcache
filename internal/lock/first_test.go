package lock

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

const holdPathEnv = "TC_TEST_HOLD_LOCK"

// TestHoldLockHelper is the other process of TestAcquireFirstAcrossProcesses.
func TestHoldLockHelper(t *testing.T) {
	path := os.Getenv(holdPathEnv)
	if path == "" {
		t.Skip("helper process only")
	}
	g, err := Acquire(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = g.Release() }()
	_, _ = os.Stdout.WriteString("held\n")
	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
}

func holdElsewhere(t *testing.T, path string) (release func()) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHoldLockHelper$")
	cmd.Env = append(os.Environ(), holdPathEnv+"="+path)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	released := false
	release = func() {
		if !released {
			released = true
			_ = in.Close()
			_ = cmd.Wait()
		}
	}
	t.Cleanup(release)
	if line, err := bufio.NewReader(out).ReadString('\n'); err != nil || line != "held\n" {
		t.Fatalf("helper: %q %v", line, err)
	}
	return release
}

func acquireFirstAsync(t *testing.T, paths []string, waited chan<- struct{}) <-chan *Guard {
	t.Helper()
	got := make(chan *Guard, 1)
	go func() {
		g, err := AcquireFirst(paths, func() { waited <- struct{}{} })
		if err != nil {
			t.Error(err)
		}
		got <- g
	}()
	return got
}

func within(t *testing.T, got <-chan *Guard) *Guard {
	t.Helper()
	select {
	case g := <-got:
		return g
	case <-time.After(5 * time.Second):
		t.Fatal("no lock within 5s")
		return nil
	}
}

func TestAcquireFirstPrefersTheFirstPath(t *testing.T) {
	dir := t.TempDir()
	paths := []string{filepath.Join(dir, "a.lock"), filepath.Join(dir, "b.lock")}
	g := within(t, acquireFirstAsync(t, paths, make(chan struct{}, 1)))
	defer func() { _ = g.Release() }()
	if other, free, err := TryAcquire(paths[1]); err != nil || !free {
		t.Fatalf("the second path is taken: free=%v err=%v", free, err)
	} else {
		_ = other.Release()
	}
}

func TestAcquireFirstAcrossProcesses(t *testing.T) {
	for _, freed := range []int{0, 1} {
		dir := t.TempDir()
		paths := []string{filepath.Join(dir, "a.lock"), filepath.Join(dir, "b.lock")}
		releases := []func(){holdElsewhere(t, paths[0]), holdElsewhere(t, paths[1])}
		waited := make(chan struct{}, 1)
		got := acquireFirstAsync(t, paths, waited)
		<-waited
		releases[freed]()
		g := within(t, got)
		// Whichever freed is the one taken, and only that one.
		if _, free, err := TryAcquire(paths[freed]); err != nil || free {
			t.Fatalf("path %d is not held: free=%v err=%v", freed, free, err)
		}
		_ = g.Release()
		other, free, err := TryAcquire(paths[freed])
		if err != nil || !free {
			t.Fatalf("path %d is still held after release: %v", freed, err)
		}
		_ = other.Release()
		releases[1-freed]()
	}
}
