package vitest

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/chsotelo/testcache/internal/fingerprint"
)

// TypeScript looks for `<source file>/tsconfig.json` while it walks up from a file. Nothing can
// exist below a file, so the probe is an ordinary "not there" and the test is cached.
func TestVitestProbeBelowAFileIsCached(t *testing.T) {
	projDir := setupFullFixtureCopy(t)
	target := "tests/probe-below-file.test.ts"
	writeFixtureFile(t, filepath.Join(projDir, filepath.FromSlash(target)), `import { existsSync } from 'node:fs';
import { expect, it } from 'vitest';
it('finds no config below a source file', () => {
  expect(existsSync('src/usedByA.ts/tsconfig.json')).toBe(false);
});
`)
	assertRunOutcome(t, projDir, target, runExpectation{summarySubstr: summaryOneRun})
	assertRunOutcome(t, projDir, target, runExpectation{summarySubstr: "tc: 1 file, 1 cached, 0 run"})
}

// When tc cannot read something a test depends on, the pass is not stored and explain names
// the path. It used to be dropped without a word, and explain answered "first run" forever.
func TestUnreadableInputReasonNamesThePath(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads through any permission")
	}
	repo := resolveRealPath(t.TempDir())
	locked := filepath.Join(repo, "locked")
	if err := os.Mkdir(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	writeTree(t, repo, map[string]string{"src/a.ts": "export const a = 1;\n"})
	env := &runEnv{
		proj:   ProjectInfo{RepoRoot: repo, ProjectRoot: repo},
		hasher: fingerprint.NewHasher(repo, nil, nil),
	}
	deps := []string{"src/a.ts", "locked/secret.json"}
	if _, ok := env.hashDepPaths(deps); ok {
		t.Fatal("a path inside a directory without search permission was hashed")
	}
	got := env.unreadableInputReason(moduleDepsResult{deps: deps})
	want := "could not read a file the test depends on: locked/secret.json (permission denied)"
	if got != want {
		t.Fatalf("reason = %q, want %q", got, want)
	}
}
