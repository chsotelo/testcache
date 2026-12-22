package vitest

import (
	"os"
	"path/filepath"
	"testing"
)

// A package without its own Vitest and without a .git above it runs the one Node would find,
// uncached; a project that has its own keeps it.
func TestVitestAboveTheRepositoryRootIsUsed(t *testing.T) {
	t.Setenv(envVitestEntry, "")
	top := resolveRealPath(t.TempDir())
	// The root counts as a repository of its own, so its parents are outside.
	pkg := filepath.Join(top, "pkg")
	entry := filepath.Join(top, "node_modules", "vitest", vitestEntryFile)
	for _, dir := range []string{pkg, filepath.Dir(entry)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFixtureFile(t, entry, "")
	t.Setenv("PATH", t.TempDir())
	if got, foreign := requestedVitest(pkg, ""); !foreign || got != entry {
		t.Fatalf("got %q %v, want %q", got, foreign, entry)
	}
	if got, foreign := requestedVitest(resolveRealPath(t.TempDir()), ""); foreign {
		t.Fatalf("no vitest anywhere, got %q", got)
	}
}
