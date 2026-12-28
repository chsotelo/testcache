package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chsotelo/testcache/internal/config"
)

// The hidden helper takes no command: whoever may run "tc *" must not get a shell from it.
func TestAlertExecTakesNoCommand(t *testing.T) {
	cfgDir, dir := t.TempDir(), t.TempDir()
	t.Setenv("TESTCACHE_CONFIG_DIR", cfgDir)
	t.Setenv("TESTCACHE_DIR", t.TempDir())
	asked, configured := filepath.Join(dir, "asked"), filepath.Join(dir, "configured")

	if code := runAlertExec([]string{"touch '" + asked + "'"}); code != exitCodeUsage {
		t.Fatalf("exit %d, want %d", code, exitCodeUsage)
	}
	if code := runAlertExec(nil); code != 0 {
		t.Fatalf("without an alertCommand there is nothing to do, got %d", code)
	}
	writeFile(t, filepath.Join(cfgDir, "config.json"), `{"alertCommand":"touch '`+configured+`'"}`, 0o644)
	if code := runAlertExec(nil); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if _, err := os.Stat(asked); !os.IsNotExist(err) {
		t.Fatal("the command given on the command line ran")
	}
	if _, err := os.Stat(configured); err != nil {
		t.Fatalf("the user's alertCommand did not run: %v", err)
	}
}

// `tc gc` in a repository that sets a short maxAgeDays must not delete other repositories' caches.
func TestGCKeepsOtherRepositoriesDespiteRepoMaxAge(t *testing.T) {
	cacheDir, repo := t.TempDir(), t.TempDir()
	t.Setenv("TESTCACHE_DIR", cacheDir)
	t.Setenv("TESTCACHE_CONFIG_DIR", t.TempDir())
	writeFile(t, filepath.Join(repo, "testcache.json"), `{"maxAgeDays":1}`, 0o644)
	other := filepath.Join(cacheDir, "0123456789abcdef0123456789abcdef")
	writeFile(t, filepath.Join(other, "stats.json"), "{}", 0o644)
	old := time.Now().Add(-time.Duration(config.DefaultMaxAgeDays/2) * 24 * time.Hour)
	for _, p := range []string{filepath.Join(other, "stats.json"), other} {
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	var out, errOut bytes.Buffer
	if code := runCLI([]string{"gc"}, repo, &out, &errOut); code != 0 {
		t.Fatalf("gc: %d %s", code, errOut.String())
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("another repository's cache was removed: %s", out.String())
	}
}
