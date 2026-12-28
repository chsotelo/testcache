package vitest

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chsotelo/testcache/internal/cache"
)

// A link swapped during the run points at an old file: only the link itself shows it.
func TestRejectFileSeesASwappedLink(t *testing.T) {
	saved, savedFine := freshInputMargin, fineInputMargin
	freshInputMargin, fineInputMargin = 200*time.Millisecond, 200*time.Millisecond
	t.Cleanup(func() { freshInputMargin, fineInputMargin = saved, savedFine })
	env, root := unitEnv(t)
	writeProjectFile(t, root, "old_a", "a")
	writeProjectFile(t, root, "old_b", "b")
	link := filepath.Join(root, "link")
	if err := os.Symlink("old_a", link); err != nil {
		t.Fatal(err)
	}
	time.Sleep(freshInputMargin + 100*time.Millisecond)
	win := openRunWindow(env, nil)
	dep := cache.DepHash{Path: "link", Hash: "sha256:x"}
	if reason := win.rejectFile(env, inputDep, dep); reason != "" {
		t.Fatalf("a resting link must be accepted: %q", reason)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("old_b", link); err != nil {
		t.Fatal(err)
	}
	if reason := win.rejectFile(env, inputDep, dep); !strings.Contains(reason, "modified during the run") {
		t.Fatalf("reason = %q", reason)
	}
}

func TestRejectFileRefusesAnUnstatableDep(t *testing.T) {
	env, root := unitEnv(t)
	if err := os.Symlink("loop", filepath.Join(root, "loop")); err != nil {
		t.Fatal(err)
	}
	reason := openRunWindow(env, nil).rejectFile(env, inputDep, cache.DepHash{Path: "loop", Hash: "sha256:x"})
	if reason == "" {
		t.Fatal("a dependency that cannot be read must not be cached")
	}
}

// Vitest selects nothing without sources, whatever the rerun triggers say.
func TestVitestRelatedWithoutSourcesReplaysNothing(t *testing.T) {
	projDir, _ := setupFixtureCopy(t)
	writeFixtureFile(t, filepath.Join(projDir, "vitest.config.ts"), `import { defineConfig } from 'vitest/config';

export default defineConfig({ test: { environment: 'node', forceRerunTriggers: ['!**/*.md'] } });
`)
	assertVitestSummary(t, projDir, "tc: 2 files, 0 cached, 2 run")
	assertVitestSummary(t, projDir, "tc: 0 files, 0 cached, 0 run", "related", "--run", "--passWithNoTests")
}

// Listing changed files must not let the repository start a program.
func TestChangedFilesDoesNotRunTheFsmonitor(t *testing.T) {
	repo := t.TempDir()
	proof := filepath.Join(t.TempDir(), "ran")
	hook := filepath.Join(t.TempDir(), "fsmonitor")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\ntouch "+proof+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "init", "-q")
	runGit(t, repo, "config", "core.fsmonitor", hook)
	if _, err := changedFiles(context.Background(), repo, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(proof); !os.IsNotExist(err) {
		t.Fatalf("the fsmonitor program ran: %v", err)
	}
}
