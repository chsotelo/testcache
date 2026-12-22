package cache

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/chsotelo/testcache/internal/runlog"
)

const (
	// formatMarkerFile names the format the whole cache root was last swept for.
	formatMarkerFile = "format-version"
	formatPrefix     = "tc/v"
)

// SweepOldFormats removes, once per format change, the entries, dependency records and
// explain records that earlier versions wrote, in every repository under the cache root. They
// can never be hits again, and explain records of old versions hold environment values in
// clear text. An explain record is reduced to its version and file, so explain can still say
// that the format changed. Quarantine lists are never touched.
func (s *Store) SweepOldFormats() {
	marker := filepath.Join(s.BaseDir, formatMarkerFile)
	if data, err := os.ReadFile(marker); err == nil && strings.TrimSpace(string(data)) == FormatVersion {
		return
	}
	current, ok := formatNumber(FormatVersion)
	items, err := os.ReadDir(s.BaseDir)
	if !ok || err != nil {
		// No cache root yet: there is nothing to sweep, and the next run marks it.
		return
	}
	for _, item := range items {
		if item.IsDir() && isRepoDirName(item.Name()) {
			sweepRepo(filepath.Join(s.BaseDir, item.Name()), current)
		}
	}
	if err := WriteFileAtomic(marker, []byte(FormatVersion+"\n"), filePerm); err != nil {
		s.Log.With(runlog.ComponentCache).Warn(runlog.EventCacheWriteFailed,
			"could not mark the cache as swept", runlog.AttrError, err)
	}
}

func formatNumber(version string) (int, bool) {
	digits, ok := strings.CutPrefix(version, formatPrefix)
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(digits)
	return n, err == nil
}

// sweepRepo keeps the directory timestamps: they are how idle repositories are told apart.
func sweepRepo(repoDir string, current int) {
	defer keepModTimes(repoDir,
		filepath.Join(repoDir, string(subdirEntries)),
		filepath.Join(repoDir, string(subdirDeps)),
		filepath.Join(repoDir, string(subdirMeta)))()
	for _, sub := range []storeSubdir{subdirEntries, subdirDeps, subdirMeta} {
		dir := filepath.Join(repoDir, string(sub))
		items, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, item := range items {
			sweepFile(filepath.Join(dir, item.Name()), sub, current)
		}
	}
}

func sweepFile(path string, sub storeSubdir, current int) {
	var head struct {
		FormatVersion string `json:"formatVersion"`
		TestFile      string `json:"testFile"`
	}
	if found, err := readJSON(path, &head); err != nil || !found {
		return
	}
	if n, ok := formatNumber(head.FormatVersion); !ok || n >= current {
		return
	}
	if sub != subdirMeta || head.TestFile == "" {
		_ = os.Remove(path)
		return
	}
	if err := writeJSONAtomic(path, TestFileMeta{FormatVersion: head.FormatVersion, TestFile: head.TestFile}); err != nil {
		_ = os.Remove(path)
	}
}

// keepModTimes returns a function that restores the modification times of dirs.
func keepModTimes(dirs ...string) func() {
	times := make(map[string]time.Time, len(dirs))
	for _, d := range dirs {
		if info, err := os.Stat(d); err == nil {
			times[d] = info.ModTime()
		}
	}
	return func() {
		for d, t := range times {
			_ = os.Chtimes(d, t, t)
		}
	}
}
