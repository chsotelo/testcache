package lock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// Lock files and their directories are private to the user, like everything tc stores.
const (
	lockDirPerm  = 0o700
	lockFilePerm = 0o600
	// slotPoll is how often a waiter for one of several locks looks again.
	slotPoll = 25 * time.Millisecond
)

// Guard represents an exclusive advisory file lock.
type Guard struct {
	file *os.File
}

// Release unlocks and closes the underlying lock file.
func (g *Guard) Release() error {
	if g == nil || g.file == nil {
		return nil
	}
	f := g.file
	g.file = nil
	unlockErr := syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	closeErr := f.Close()
	if unlockErr != nil {
		return fmt.Errorf("unlock %s: %w", f.Name(), unlockErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close lock %s: %w", f.Name(), closeErr)
	}
	return nil
}

// Acquire acquires an exclusive lock on path. If the lock is held by another process,
// onWait is called once before blocking until the lock is granted.
func Acquire(path string, onWait func()) (*Guard, error) {
	return acquire(path, syscall.LOCK_EX, onWait)
}

// AcquireShared acquires a shared lock on path: any number of holders at once, none while
// somebody holds the path exclusively.
func AcquireShared(path string, onWait func()) (*Guard, error) {
	return acquire(path, syscall.LOCK_SH, onWait)
}

// acquire retries when the file it locked is no longer the one at path: whoever removes a
// lock file (tc gc, tc clean) holds it while doing so, and a waiter that then got the
// removed file would exclude nobody.
func acquire(path string, how int, onWait func()) (*Guard, error) {
	if err := os.MkdirAll(filepath.Dir(path), lockDirPerm); err != nil {
		return nil, fmt.Errorf("create lock dir: %w", err)
	}
	for {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, lockFilePerm)
		if err != nil {
			return nil, fmt.Errorf("open lock %s: %w", path, err)
		}
		if err := flockWait(f, how, &onWait); err != nil {
			_ = f.Close()
			return nil, fmt.Errorf("flock %s: %w", path, err)
		}
		if stillAt(f, path) {
			return &Guard{file: f}, nil
		}
		_ = f.Close()
	}
}

// flockWait locks f, calling onWait (once over all attempts) before it has to block.
func flockWait(f *os.File, how int, onWait *func()) error {
	err := flock(f, how|syscall.LOCK_NB)
	if err == nil || !isWouldBlock(err) {
		return err
	}
	if notify := *onWait; notify != nil {
		*onWait = nil
		notify()
	}
	return flock(f, how)
}

// stillAt reports whether path still names the file f was opened from.
func stillAt(f *os.File, path string) bool {
	held, err := f.Stat()
	if err != nil {
		return false
	}
	current, err := os.Stat(path)
	return err == nil && os.SameFile(held, current)
}

// AcquireSlot acquires one of maxSlots semaphore lock files in dir.
func AcquireSlot(dir, prefix string, maxSlots int, onWait func()) (*Guard, error) {
	if maxSlots <= 1 {
		return Acquire(filepath.Join(dir, prefix+"-0.lock"), onWait)
	}
	paths := make([]string, maxSlots)
	for i := range paths {
		paths[i] = filepath.Join(dir, fmt.Sprintf("%s-%d.lock", prefix, i))
	}
	return AcquireFirst(paths, onWait)
}

// AcquireFirst acquires whichever of paths is free first, an earlier one before a later one.
// It polls, so it never waits on one lock while another is free. onWait is called once before
// the first wait.
func AcquireFirst(paths []string, onWait func()) (*Guard, error) {
	for {
		for _, p := range paths {
			g, ok, err := TryAcquire(p)
			if err != nil {
				return nil, err
			}
			if ok {
				return g, nil
			}
		}
		if onWait != nil {
			onWait()
			onWait = nil
		}
		time.Sleep(slotPoll)
	}
}

// TryAcquire attempts to acquire an exclusive non-blocking lock on path.
// It returns (guard, true, nil) on success, or (nil, false, nil) if held elsewhere.
func TryAcquire(path string) (*Guard, bool, error) {
	if err := os.MkdirAll(filepath.Dir(path), lockDirPerm); err != nil {
		return nil, false, fmt.Errorf("create lock dir: %w", err)
	}
	return tryAcquire(path)
}

func tryAcquire(path string) (*Guard, bool, error) {
	for {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, lockFilePerm)
		if err != nil {
			return nil, false, fmt.Errorf("open lock %s: %w", path, err)
		}
		if err := flock(f, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			_ = f.Close()
			if isWouldBlock(err) {
				return nil, false, nil
			}
			return nil, false, fmt.Errorf("try flock %s: %w", path, err)
		}
		if stillAt(f, path) {
			return &Guard{file: f}, true, nil
		}
		_ = f.Close()
	}
}

func flock(f *os.File, how int) error {
	for {
		err := syscall.Flock(int(f.Fd()), how)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		return err
	}
}

func isWouldBlock(err error) bool {
	return errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN)
}
