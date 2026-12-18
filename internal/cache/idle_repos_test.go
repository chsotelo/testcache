package cache

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRemoveIdleRepositories(t *testing.T) {
	base := t.TempDir()
	now := time.Now()
	const (
		idle    = "0123456789abcdef0123456789abcdef"
		recent  = "fedcba9876543210fedcba9876543210"
		current = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	)
	old := now.Add(-40 * 24 * time.Hour)
	for _, id := range []string{idle, recent, current} {
		dir := filepath.Join(base, id)
		if err := os.MkdirAll(filepath.Join(dir, "entries"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "stats.json"), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{filepath.Join(dir, "entries"), filepath.Join(dir, "stats.json"), dir} {
			if err := os.Chtimes(p, old, old); err != nil {
				t.Fatal(err)
			}
		}
	}
	// A run of "recent" ten days ago updated its stats.
	tenDays := now.Add(-10 * 24 * time.Hour)
	if err := os.Chtimes(filepath.Join(base, recent, "stats.json"), tenDays, tenDays); err != nil {
		t.Fatal(err)
	}
	// Not a repository directory: left alone however old.
	other := filepath.Join(base, "not-a-repo")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(other, old, old)
	// Left by an interrupted earlier pass.
	if err := os.MkdirAll(filepath.Join(base, idleTrashPrefix+"x", "entries"), 0o755); err != nil {
		t.Fatal(err)
	}

	if got := RemoveIdleRepositories(base, current, 30*24*time.Hour, now, nil); got != 1 {
		t.Fatalf("removed %d, want 1", got)
	}
	for name, want := range map[string]bool{idle: false, recent: true, current: true, "not-a-repo": true, idleTrashPrefix + "x": false} {
		_, err := os.Stat(filepath.Join(base, name))
		if exists := err == nil; exists != want {
			t.Errorf("%s: exists=%v, want %v", name, exists, want)
		}
	}
	if got := RemoveIdleRepositories(base, current, 0, now, nil); got != 0 {
		t.Fatalf("maxAge 0 must remove nothing, removed %d", got)
	}
}
