package cache

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/chsotelo/testcache/internal/lock"
)

// activeLockName is held shared by every run while it uses a repository's cache, and
// exclusively by whoever deletes that cache.
const activeLockName = "active.lock"

// ErrCacheInUse reports a cache that was not deleted because a run is using it.
var ErrCacheInUse = errors.New("the cache is in use by a running tc; try again when it finishes")

func activeLockPath(repoDir string) string {
	return filepath.Join(repoDir, string(subdirLocks), activeLockName)
}

// HoldForRun marks the repository's cache as in use until the guard is released, waiting for
// a deletion that is under way.
func (s *Store) HoldForRun() (*lock.Guard, error) {
	return lock.AcquireShared(activeLockPath(s.RepoDir), nil)
}

// Clean removes cached data for this repository, or for all repositories when all is true.
// Only what tc created is removed: TESTCACHE_DIR may name a directory that holds other
// things too. A repository a run is using is left alone and reported as ErrCacheInUse.
func (s *Store) Clean(all bool) error {
	if !all {
		if err := removeRepoDir(s.BaseDir, filepath.Base(s.RepoDir)); err != nil {
			return fmt.Errorf("clean cache %s: %w", s.RepoDir, err)
		}
		return nil
	}
	items, err := os.ReadDir(s.BaseDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("clean cache %s: %w", s.BaseDir, err)
	}
	var failed []error
	for _, item := range items {
		if err := removeRootItem(s.BaseDir, item); err != nil {
			failed = append(failed, fmt.Errorf("%s: %w", item.Name(), err))
		}
	}
	if err := errors.Join(failed...); err != nil {
		return fmt.Errorf("clean cache %s: %w", s.BaseDir, err)
	}
	// Fails while something tc did not create is in it, which then stays with its directory.
	_ = os.Remove(s.BaseDir)
	return nil
}

func removeRootItem(baseDir string, item os.DirEntry) error {
	name := item.Name()
	path := filepath.Join(baseDir, name)
	switch {
	case item.IsDir() && isRepoDirName(name):
		return removeRepoDir(baseDir, name)
	case item.IsDir() && isTrashName(name):
		return os.RemoveAll(path)
	case !item.IsDir() && isCacheRootFile(name):
		return os.Remove(path)
	default:
		return nil
	}
}

// removeRepoDir deletes one repository's cache unless a run is using it. It is renamed first,
// so a run starting now builds a new one instead of writing into a half-deleted tree.
func removeRepoDir(baseDir, name string) error {
	dir := filepath.Join(baseDir, name)
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	guard, free, err := lock.TryAcquire(activeLockPath(dir))
	if err != nil {
		return err
	}
	if !free {
		return ErrCacheInUse
	}
	// The lock file is deleted with the directory: a run waiting on it notices and retries.
	defer func() { _ = guard.Release() }()
	trash := filepath.Join(baseDir, idleTrashPrefix+name)
	if err := os.RemoveAll(trash); err != nil {
		return err
	}
	if err := os.Rename(dir, trash); err != nil {
		return err
	}
	return os.RemoveAll(trash)
}
