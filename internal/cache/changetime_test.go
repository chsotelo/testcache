package cache

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestChangeTimeIsNotTheModificationTime(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if since := time.Since(ChangeTime(info)); since > time.Minute || since < -time.Minute {
		t.Fatalf("change time is %s old, want the time of the Chtimes call", since)
	}
}
