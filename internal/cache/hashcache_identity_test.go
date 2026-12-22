package cache

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Generators and archive tools restore the modification time. The content changed all the
// same, in place or by replacing the file, and the cached digest must not survive it.
func TestHashCacheNoticesContentChangedUnderTheSameSizeAndMtime(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	inPlace, replaced := filepath.Join(dir, "a.ts"), filepath.Join(dir, "b.ts")
	old := time.Now().Add(-time.Hour)
	put := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	put(inPlace, "A = 1")
	put(replaced, "B = 1")
	time.Sleep(2100 * time.Millisecond) // Old enough to be remembered.

	cachePath := filepath.Join(dir, "filehashes.json")
	hc, err := LoadFileHashCache(cachePath)
	if err != nil {
		t.Fatal(err)
	}
	hash := func(path string) string {
		t.Helper()
		digest, err := hc.HashFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return digest
	}
	beforeInPlace, beforeReplaced := hash(inPlace), hash(replaced)
	if err := hc.Save(); err != nil {
		t.Fatal(err)
	}

	put(inPlace, "A = 2")
	put(replaced+".new", "B = 2")
	if err := os.Rename(replaced+".new", replaced); err != nil {
		t.Fatal(err)
	}
	if hc, err = LoadFileHashCache(cachePath); err != nil {
		t.Fatal(err)
	}
	if hash(inPlace) == beforeInPlace {
		t.Error("an edit that kept size and mtime reused the old digest")
	}
	if hash(replaced) == beforeReplaced {
		t.Error("a file moved over another reused the old digest")
	}
}
