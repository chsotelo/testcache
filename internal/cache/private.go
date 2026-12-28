package cache

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/chsotelo/testcache/internal/runlog"
)

// Everything tc stores is private to the user: entries hold test output, and records name
// files and environment variables of the project.
const (
	dirPerm  os.FileMode = 0o700
	filePerm os.FileMode = 0o600
	// othersPerm are the permission bits nothing under the cache may have.
	othersPerm os.FileMode = 0o077
)

// corruptError marks a file that was read whole and whose content is wrong. Every other read
// failure (no descriptors left, permission denied, I/O error) says nothing about the file,
// which must then stay on disk.
type corruptError struct{ err error }

func (e corruptError) Error() string { return "corrupt cache file: " + e.err.Error() }

func (e corruptError) Unwrap() error { return e.err }

func isCorrupt(err error) bool {
	var c corruptError
	return errors.As(err, &c)
}

// readJSON decodes path into dst. A missing file is (false, nil); content that cannot be
// decoded is a corruptError; anything else is the I/O error.
func readJSON(path string, dst any) (bool, error) {
	data, err := readPrivate(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if err := json.Unmarshal(data, dst); err != nil {
		return false, corruptError{err}
	}
	return true, nil
}

// readPrivate reads a cache file, narrowing the permissions an earlier version gave it.
func readPrivate(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.Mode().IsRegular() && info.Mode().Perm()&othersPerm != 0 {
		// Best effort: the private parent directory protects the file either way.
		_ = f.Chmod(filePerm)
	}
	return io.ReadAll(f)
}

// tighten makes the cache directories of an existing store private. The cache root is only
// touched when everything in it is tc's: TESTCACHE_DIR may name a directory shared with
// other things, whose permissions are not tc's to change.
func (s *Store) tighten() {
	if s.BaseDir == "" {
		return
	}
	if wider(s.BaseDir) && holdsOnlyCacheFiles(s.BaseDir) {
		s.chmodPrivate(s.BaseDir)
	}
	if wider(s.RepoDir) {
		s.chmodPrivate(s.RepoDir)
	}
}

func wider(dir string) bool {
	info, err := os.Stat(dir)
	return err == nil && info.IsDir() && info.Mode().Perm()&othersPerm != 0
}

func (s *Store) chmodPrivate(dir string) {
	if err := os.Chmod(dir, dirPerm); err != nil {
		s.Log.With(runlog.ComponentCache).Debug(runlog.EventCacheWriteFailed,
			"could not make a cache directory private", "dir", dir, runlog.AttrError, err)
	}
}

// CheckWritable reports why a Vitest run could not be given its runtime files.
func (s *Store) CheckWritable() error {
	if err := os.MkdirAll(s.RuntimeDir(), dirPerm); err != nil {
		return err
	}
	probe, err := os.CreateTemp(s.RuntimeDir(), atomicTempPrefix+"*")
	if err != nil {
		return err
	}
	return errors.Join(probe.Close(), os.Remove(probe.Name()))
}

// rootFiles are the files tc keeps directly in the cache root.
var rootFiles = []string{
	runlog.FileName, "runs.lock", "alert-error.log", "preload-errors.log",
	nodeVersionsFile, envKeyFile, formatMarkerFile,
}

// isCacheRootFile reports a file tc created in the cache root, rotated logs included.
func isCacheRootFile(name string) bool {
	return slices.Contains(rootFiles, name) || strings.HasPrefix(name, atomicTempPrefix) ||
		strings.HasPrefix(name, runlog.FileName+".")
}

func holdsOnlyCacheFiles(baseDir string) bool {
	items, err := os.ReadDir(baseDir)
	if err != nil {
		return false
	}
	for _, item := range items {
		name := item.Name()
		if item.IsDir() {
			if !isRepoDirName(strings.TrimPrefix(filepath.Base(name), idleTrashPrefix)) {
				return false
			}
			continue
		}
		if !isCacheRootFile(name) {
			return false
		}
	}
	return true
}
