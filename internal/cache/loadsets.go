package cache

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// A test can load hundreds of modules without using any of them, and the files of a suite
// load mostly the same ones. A dependency record names such a list by its content, so it is
// stored once. A snapshot keeps the hash each module had when a pass was stored, so that
// explain can name the one that changed.

const snapshotPrefix = "snap-"

type loadSet struct {
	Paths []string `json:"paths"`
}

type loadSnapshot struct {
	Hashes []DepHash `json:"hashes"`
}

// ErrLoadSetMissing reports a list that a record names and that is gone or unreadable. What
// the record stands for is then unknown, so it cannot be a hit.
var ErrLoadSetMissing = errors.New("the stored list of loaded modules is missing")

func loadSetID(paths []string) string {
	data, _ := json.Marshal(paths)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (s *Store) loadPath(name string) string {
	return filepath.Join(s.RepoDir, string(subdirLoads), name+string(extJSON))
}

// SaveLoadSet stores a list of modules, once, and returns its id.
func (s *Store) SaveLoadSet(paths []string) (string, error) {
	id := loadSetID(paths)
	if err := saveOnce(s.loadPath(id), loadSet{Paths: paths}); err != nil {
		return "", fmt.Errorf("save loaded modules %s: %w", id, err)
	}
	return id, nil
}

// LoadLoadSet returns the list stored under id. A list that does not match its id is removed.
func (s *Store) LoadLoadSet(id string) ([]string, error) {
	p := s.loadPath(id)
	var set loadSet
	found, err := readJSON(p, &set)
	if isCorrupt(err) || (found && loadSetID(set.Paths) != id) {
		s.reportCorrupt(p, err)
		_ = os.Remove(p)
		return nil, ErrLoadSetMissing
	}
	if err != nil || !found {
		return nil, errors.Join(ErrLoadSetMissing, err)
	}
	return set.Paths, nil
}

// SaveLoadSnapshot keeps the module hashes behind the combined hash key, once.
func (s *Store) SaveLoadSnapshot(key string, hashes []DepHash) error {
	return saveOnce(s.loadPath(snapshotPrefix+key), loadSnapshot{Hashes: hashes})
}

// saveOnce writes a file named by its content, or marks the one already there as used.
func saveOnce(path string, src any) error {
	if _, err := os.Stat(path); err == nil {
		touchIfStale(path, time.Now())
		return nil
	}
	return writeJSONAtomic(path, src)
}

// LoadLoadSnapshot returns the module hashes kept for key, nil when there are none. Only
// explain reads it: nothing is decided on it.
func (s *Store) LoadLoadSnapshot(key string) []DepHash {
	var snap loadSnapshot
	if found, err := readJSON(s.loadPath(snapshotPrefix+key), &snap); err != nil || !found {
		return nil
	}
	return snap.Hashes
}

// TouchLoadSet marks a list as used, as TouchHit does for the records that name it.
func (s *Store) TouchLoadSet(id string) {
	touchIfStale(s.loadPath(id), time.Now())
}
