package vitest

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// The workers report module paths as V8 saw them. realPaths decides which of them a test can
// depend on, after resolving symlinks: what a worker used to do for itself on every file.
func TestRealPathsKeepsOnlyProjectModules(t *testing.T) {
	repo := resolveRealPath(t.TempDir())
	outside := resolveRealPath(t.TempDir())
	runtimeDir := filepath.Join(repo, ".tc-runtime")
	writeTree(t, repo, map[string]string{
		"src/a.ts":                  "export const a = 1;\n",
		"src/b.ts":                  "export const b = 1;\n",
		"tests/a.test.ts":           "\n",
		"node_modules/pkg/index.js": "\n",
		".git/hooks/pre-commit":     "\n",
		".tc-runtime/setup.mjs":     "\n",
	})
	writeTree(t, outside, map[string]string{"shared.ts": "\n"})
	links := map[string]string{
		"src-link":        filepath.Join(repo, "src"),
		"vendored.ts":     filepath.Join(repo, "node_modules", "pkg", "index.js"),
		"outside-link.ts": filepath.Join(outside, "shared.ts"),
		"test-link.ts":    filepath.Join(repo, "tests", "a.test.ts"),
	}
	for name, target := range links {
		if err := os.Symlink(target, filepath.Join(repo, name)); err != nil {
			t.Fatal(err)
		}
	}
	in := func(rel string) string { return filepath.Join(repo, filepath.FromSlash(rel)) }
	testFile := in("tests/a.test.ts")

	paths := newRealPaths(repo, runtimeDir)
	got := paths.projectModules([]string{
		in("src/a.ts"),
		in("src-link/b.ts"),             // a symlinked directory: kept under its real path
		in("vendored.ts"),               // resolves into an installed package
		in("outside-link.ts"),           // resolves outside the repository
		filepath.Join(outside, "x.ts"),  // outside the repository
		in("test-link.ts"),              // resolves to the test file itself
		testFile,                        // the test file itself
		in(".git/hooks/pre-commit"),     // git internals
		in(".tc-runtime/setup.mjs"),     // tc's own runtime files
		in("src/generated/missing.ts"),  // does not exist: kept, its absence is an input
		in("node_modules/pkg/index.js"), // an installed package
	}, testFile)
	want := []string{in("src/a.ts"), in("src/b.ts"), in("src/generated/missing.ts")}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("projectModules =\n  %v\nwant\n  %v", got, want)
	}
}

func TestRealPathsNormalizeDeps(t *testing.T) {
	repo := resolveRealPath(t.TempDir())
	outside := resolveRealPath(t.TempDir())
	writeTree(t, repo, map[string]string{"src/a.ts": "\n", "src/b.ts": "\n"})
	if err := os.Symlink(filepath.Join(repo, "src"), filepath.Join(repo, "alias")); err != nil {
		t.Fatal(err)
	}
	paths := newRealPaths(repo, filepath.Join(repo, ".tc-runtime"))
	deps := []string{
		filepath.Join(repo, "src", "b.ts"),
		filepath.Join(repo, "alias", "a.ts"),
		filepath.Join(repo, "src", "a.ts"),
		filepath.Join(outside, "x.ts"),
		repo,
	}
	want := []string{"src/a.ts", "src/b.ts"}
	// Twice: the second call answers from what the first one resolved.
	for i := 0; i < 2; i++ {
		if got := paths.normalizeDeps(deps); !reflect.DeepEqual(got, want) {
			t.Fatalf("call %d: normalizeDeps = %v, want %v", i+1, got, want)
		}
	}
}
