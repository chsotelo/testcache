package cache

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"sync"
	"time"
)

// statSettle is how old a file's last change must be before its digest is remembered: a
// second write within the timestamp's resolution would look like the first.
const statSettle = 2 * time.Second

// FileHashEntry records a cached SHA-256 digest with the identity of the file it was read
// from. A program can restore size and mtime; it cannot set ctime.
type FileHashEntry struct {
	Size      int64  `json:"size"`
	MtimeNano int64  `json:"mtimeNano"`
	CtimeNano int64  `json:"ctimeNano,omitempty"`
	Inode     uint64 `json:"inode,omitempty"`
	SHA256    string `json:"sha256"`
}

// FileHashCache accelerates repeated SHA-256 hashing of files by (path, size, mtime, ctime,
// inode).
type FileHashCache struct {
	path    string
	mu      sync.Mutex
	entries map[string]FileHashEntry
	dirty   bool
}

// LoadFileHashCache reads the persisted file-hash cache from path.
func LoadFileHashCache(path string) (*FileHashCache, error) {
	c := &FileHashCache{
		path:    path,
		entries: make(map[string]FileHashEntry),
	}
	var loaded map[string]FileHashEntry
	found, err := readJSON(path, &loaded)
	if err != nil || (found && loaded == nil) {
		// Corrupted or null index is treated as a miss and removed.
		_ = os.Remove(path)
		return c, nil
	}
	if found {
		for k, v := range loaded {
			if k != "" && v.SHA256 != "" {
				c.entries[k] = v
			}
		}
	}
	return c, nil
}

// HashFile returns the SHA-256 hex digest of absPath, reusing cached hashes when
// the file's identity matches (and it last changed longer ago than statSettle).
func (c *FileHashCache) HashFile(absPath string) (string, error) {
	return c.hashCached(absPath, absPath, func() (string, error) {
		return sha256File(absPath)
	})
}

// HashFileTransformed returns a cached digest for absPath under cacheKeyPrefix,
// computing the digest from file bytes via computeFn on cache miss.
func (c *FileHashCache) HashFileTransformed(absPath, cacheKeyPrefix string, computeFn func([]byte) (string, error)) (string, error) {
	key := cacheKeyPrefix + "\x00" + absPath
	return c.hashCached(absPath, key, func() (string, error) {
		data, err := os.ReadFile(absPath)
		if err != nil {
			return "", fmt.Errorf("read %s: %w", absPath, err)
		}
		return computeFn(data)
	})
}

func (c *FileHashCache) hashCached(absPath, cacheKey string, computeFn func() (string, error)) (string, error) {
	info, err := os.Stat(absPath)
	if err != nil {
		return "", fmt.Errorf("stat %s: %w", absPath, err)
	}
	changed := ChangeTime(info)
	current := FileHashEntry{
		Size:      info.Size(),
		MtimeNano: info.ModTime().UnixNano(),
		CtimeNano: changed.UnixNano(),
		Inode:     inode(info),
	}
	// Without a change time nothing says the content is the same, so nothing is reused.
	settled := !changed.IsZero() && time.Since(changed) >= statSettle && time.Since(info.ModTime()) >= statSettle

	c.mu.Lock()
	cached, ok := c.entries[cacheKey]
	c.mu.Unlock()
	current.SHA256 = cached.SHA256
	if ok && settled && cached == current {
		return cached.SHA256, nil
	}

	digest, err := computeFn()
	if err != nil {
		return "", err
	}

	if settled {
		current.SHA256 = digest
		c.mu.Lock()
		c.entries[cacheKey] = current
		c.dirty = true
		c.mu.Unlock()
	}
	return digest, nil
}

// blobKeyPrefix marks the entries that map a git blob id to the digest of that content. "2"
// leaves behind the pairs recorded without checking that the content hashes to the id.
const blobKeyPrefix = "blob2\x00"

// LookupBlobDigest returns the digest recorded for a git blob id.
func (c *FileHashCache) LookupBlobDigest(blobID string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[blobKeyPrefix+blobID]
	return entry.SHA256, ok && entry.SHA256 != ""
}

// StoreBlobDigest records the digest of the content a git blob id stands for.
func (c *FileHashCache) StoreBlobDigest(blobID, digest string) {
	if blobID == "" || digest == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[blobKeyPrefix+blobID] = FileHashEntry{SHA256: digest}
	c.dirty = true
}

// Save writes updated file-hash cache entries to disk if any changed.
func (c *FileHashCache) Save() error {
	c.mu.Lock()
	if !c.dirty {
		c.mu.Unlock()
		return nil
	}
	snapshot := make(map[string]FileHashEntry, len(c.entries))
	for k, v := range c.entries {
		snapshot[k] = v
	}
	c.dirty = false
	c.mu.Unlock()
	return writeJSONAtomic(c.path, snapshot)
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
