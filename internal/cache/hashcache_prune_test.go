package cache

import (
	"path/filepath"
	"testing"
	"time"
)

func TestGCPrunesFileHashes(t *testing.T) {
	store := NewStore(t.TempDir(), "/tmp/gc-hashes")
	now := time.Now()
	day := int64(now.Unix() / secondsPerDay)
	alive := filepath.Join(t.TempDir(), "alive")
	if err := WriteFileAtomic(alive, []byte("x"), filePerm); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(t.TempDir(), "gone")
	path := filepath.Join(store.RepoDir, fileHashesName)
	entries := map[string]FileHashEntry{
		alive:                      {SHA256: "a", UsedDay: day},
		"norm\x00" + alive:         {SHA256: "a"},
		gone:                       {SHA256: "a", UsedDay: day},
		"norm\x00" + gone:          {SHA256: "a", UsedDay: day},
		blobKeyPrefix + "recent":   {SHA256: "a", UsedDay: day - 1},
		blobKeyPrefix + "outdated": {SHA256: "a", UsedDay: day - 40},
	}
	if err := writeJSONAtomic(path, entries); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RunGC(GCOptions{MaxAge: 30 * 24 * time.Hour, Now: now, Blocking: true}); err != nil {
		t.Fatal(err)
	}
	kept, err := LoadFileHashCache(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(kept.entries) != 3 {
		t.Fatalf("kept %v", kept.entries)
	}
	for _, key := range []string{alive, "norm\x00" + alive, blobKeyPrefix + "recent"} {
		if kept.entries[key].UsedDay == 0 {
			t.Fatalf("%q was dropped or has no day of use: %v", key, kept.entries)
		}
	}
}
