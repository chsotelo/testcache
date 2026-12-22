package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/chsotelo/testcache/internal/cache"
	"github.com/chsotelo/testcache/internal/config"
)

// The log names a repository by its cache directory, also when tc stands aside.
func TestDisabledRunLogsTheCacheDirectoryName(t *testing.T) {
	p := newFakeProject(t, 0)
	if err := os.MkdirAll(filepath.Join(p.dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(config.EnvDisable, "1")
	if code := executeLoggedRun(runInvocation{
		command: cmdVitest, label: programName, mode: "cache", args: []string{"run"},
		workDir: p.dir, stdout: &p.stdout, stderr: &p.stderr,
	}); code != 0 {
		t.Fatalf("exit %d: %s", code, p.stderr.String())
	}
	want := cache.NewStore(p.cacheDir, p.dir).RepoID
	if got := p.readOnlyRun(t).RepoID; got != want {
		t.Fatalf("repo_id = %s, want %s", got, want)
	}
}
