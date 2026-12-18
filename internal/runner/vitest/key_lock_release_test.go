package vitest

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chsotelo/testcache/internal/lock"
	"github.com/chsotelo/testcache/internal/runner"
)

// A run that fails after taking the key locks of its missed files must still free them:
// otherwise every later run in the same process waits on them forever.
func TestKeyLocksAreReleasedWhenTheRunFails(t *testing.T) {
	projDir, cacheDir := setupFixtureCopy(t)
	if code, out, _ := runVitestFixture(t, projDir, false); code != 0 {
		t.Fatalf("cold run: code=%d out:\n%s", code, out)
	}
	testFile := filepath.Join(projDir, "tests", "a.test.ts")
	src, err := os.ReadFile(testFile)
	if err != nil {
		t.Fatal(err)
	}
	writeFixtureFile(t, testFile, string(src)+"\nexport const edited = 1;\n")

	runtimeDir := findStoreDir(t, cacheDir, "runtime")
	if err := os.Chmod(runtimeDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(runtimeDir, 0o755) })

	var out, errOut strings.Builder
	_, runErr := New().RunTests(context.Background(), runner.RunOptions{
		WorkDir: projDir, NoRevalidate: true, Stdout: &out, Stderr: &errOut,
	})
	if runErr == nil {
		t.Fatalf("a read-only runtime dir must fail the run:\n%s%s", out.String(), errOut.String())
	}

	keyLocks, err := filepath.Glob(filepath.Join(filepath.Dir(runtimeDir), "locks", "key-*.lock"))
	if err != nil || len(keyLocks) == 0 {
		t.Fatalf("no key locks found (err=%v)", err)
	}
	for _, p := range keyLocks {
		g, ok, err := lock.TryAcquire(p)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			t.Fatalf("%s is still held after the failed run", filepath.Base(p))
		}
		_ = g.Release()
	}
}

// findStoreDir returns the only directory called name under the cache dir.
func findStoreDir(t *testing.T, cacheDir, name string) string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(cacheDir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() && d.Name() == name {
			found = append(found, p)
			return filepath.SkipDir
		}
		return err
	})
	if err != nil || len(found) != 1 {
		t.Fatalf("want one %q dir under %s, got %v (err=%v)", name, cacheDir, found, err)
	}
	return found[0]
}
