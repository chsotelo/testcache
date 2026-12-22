package cache

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

const (
	// fileQuarantineName is read and written whatever format the rest of the cache has.
	fileQuarantineName = "quarantined.json"
	// legacyQuarantineName is what earlier versions wrote, and deleted when its format was not
	// theirs: a list of its own keeps one of them sharing the cache from erasing this one.
	legacyQuarantineName = "quarantine.json"
	quarantineLockName   = "quarantine.lock"
	quarantineVersion    = "quarantine/1"
	corruptSuffix        = ".corrupt"
)

// ErrQuarantineCorrupt reports a quarantine list that could not be parsed. The file has been
// set aside, not deleted.
var ErrQuarantineCorrupt = errors.New("the quarantine list is corrupt")

// QuarantineEntry records a test file that failed revalidation or verification with identical inputs.
type QuarantineEntry struct {
	TestFile string `json:"testFile"`
	// Project is the Vitest project the file failed in. Empty when the suite declares none; an
	// entry without a project holds the file back in every project.
	Project     string   `json:"project,omitempty"`
	Date        string   `json:"date"`
	FailedTests []string `json:"failedTests,omitempty"`
	Reason      string   `json:"reason,omitempty"`
}

type quarantineFile struct {
	FormatVersion string            `json:"formatVersion"`
	Entries       []QuarantineEntry `json:"entries"`
}

// LoadQuarantine reads the quarantined test entries of this repository. An error means the
// list is not known, and no test may then be taken as not quarantined.
func (s *Store) LoadQuarantine() ([]QuarantineEntry, error) {
	var all []QuarantineEntry
	// The legacy list first: an entry in the current one replaces it.
	for _, name := range []string{legacyQuarantineName, fileQuarantineName} {
		entries, err := readQuarantine(filepath.Join(s.RepoDir, name))
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			all = upsertQuarantineEntry(all, e)
		}
	}
	sortQuarantineEntries(all)
	return all, nil
}

func readQuarantine(path string) ([]QuarantineEntry, error) {
	var qf quarantineFile
	found, err := readJSON(path, &qf)
	if err != nil && !isCorrupt(err) {
		return nil, fmt.Errorf("read quarantine list %s: %w", path, err)
	}
	damaged := err != nil || (found && (qf.FormatVersion == "" ||
		slices.ContainsFunc(qf.Entries, func(e QuarantineEntry) bool { return e.TestFile == "" })))
	if !damaged {
		return qf.Entries, nil
	}
	aside := path + corruptSuffix
	if _, err := os.Lstat(aside); err == nil {
		aside = fmt.Sprintf("%s.%d%s", path, time.Now().UnixNano(), corruptSuffix)
	}
	if err := os.Rename(path, aside); err != nil {
		return nil, fmt.Errorf("set aside the corrupt quarantine list %s: %w", path, err)
	}
	return nil, fmt.Errorf("%w: kept as %s", ErrQuarantineCorrupt, aside)
}

// AddQuarantine records or updates a quarantined test file under an advisory file lock.
func (s *Store) AddQuarantine(entry QuarantineEntry) error {
	if entry.TestFile == "" {
		return errors.New("quarantine entry missing testFile")
	}
	defer s.releaseLock(s.optionalLock(quarantineLockName), "quarantine")

	entries, err := s.LoadQuarantine()
	if errors.Is(err, ErrQuarantineCorrupt) {
		// The damaged list is aside now: start a new one with this entry.
		entries, err = s.LoadQuarantine()
	}
	if err != nil {
		return err
	}
	entries = upsertQuarantineEntry(entries, entry)
	return s.saveQuarantineLocked(entries)
}

// RemoveQuarantine releases a test file from quarantine in every project.
func (s *Store) RemoveQuarantine(testFile string) (bool, error) {
	return s.removeQuarantineWhere(func(e QuarantineEntry) bool { return e.TestFile == testFile })
}

// RemoveQuarantinePair releases one (project, file) pair from quarantine.
func (s *Store) RemoveQuarantinePair(project, testFile string) (bool, error) {
	return s.removeQuarantineWhere(func(e QuarantineEntry) bool {
		return e.Project == project && e.TestFile == testFile
	})
}

func (s *Store) removeQuarantineWhere(match func(QuarantineEntry) bool) (bool, error) {
	defer s.releaseLock(s.optionalLock(quarantineLockName), "quarantine")

	entries, err := s.LoadQuarantine()
	if err != nil {
		return false, err
	}
	total := len(entries)
	kept := slices.DeleteFunc(entries, match)
	if len(kept) == total {
		return false, nil
	}
	if err := s.saveQuarantineLocked(kept); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) saveQuarantineLocked(entries []QuarantineEntry) error {
	sortQuarantineEntries(entries)
	qf := quarantineFile{FormatVersion: quarantineVersion, Entries: entries}
	if err := writeJSONAtomic(filepath.Join(s.RepoDir, fileQuarantineName), qf); err != nil {
		return fmt.Errorf("save quarantine: %w", err)
	}
	// Its entries are in the new list now; left behind, a released one would come back.
	if err := os.Remove(filepath.Join(s.RepoDir, legacyQuarantineName)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove the old quarantine list: %w", err)
	}
	return nil
}

func upsertQuarantineEntry(entries []QuarantineEntry, entry QuarantineEntry) []QuarantineEntry {
	for i := range entries {
		if entries[i].TestFile == entry.TestFile && entries[i].Project == entry.Project {
			entries[i] = entry
			return entries
		}
	}
	return append(entries, entry)
}

func sortQuarantineEntries(entries []QuarantineEntry) {
	sort.Slice(entries, func(i, j int) bool {
		if c := strings.Compare(entries[i].TestFile, entries[j].TestFile); c != 0 {
			return c < 0
		}
		return entries[i].Project < entries[j].Project
	})
}
