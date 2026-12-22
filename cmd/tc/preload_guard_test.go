package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chsotelo/testcache/internal/integrate"
)

// execve of a file that is not a program aborts Node instead of throwing, so the preload has
// to refuse it and run plain Vitest.
func TestNodePreloadRefusesAFileThatIsNotAProgram(t *testing.T) {
	preload := writeNodePreload(t)
	cases := map[string]string{
		"garbage":       strings.Repeat("garbage\n", 64<<10),
		"tiny ELF file": "\x7fELF" + strings.Repeat("\x00", 100),
		"empty":         "",
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			proj := copyFixtureProject(t)
			cacheDir := filepath.Join(filepath.Dir(proj), "cache")
			fake := filepath.Join(t.TempDir(), "tc")
			writeFile(t, fake, content, 0o755)

			res := runVitestBin(t, preload, preloadRun{proj: proj, cacheDir: cacheDir, tcPath: fake, args: []string{"run"}})
			if res.exit != 0 || !strings.Contains(res.stdout, plainTwoPassed) {
				t.Fatalf("plain Vitest must run: exit %d\n%s\n%s", res.exit, res.stdout, res.stderr)
			}
			logPath := filepath.Join(cacheDir, integrate.NodePreloadErrorLog)
			logged, err := os.ReadFile(logPath)
			if err != nil || !strings.Contains(string(logged), "not a native executable") {
				t.Fatalf("the failure must be logged: %q %v", logged, err)
			}
			assertMode(t, logPath, 0o600)
		})
	}
}

// tc learns which Vitest was launched. The test binary stands in for tc: see TestMain.
func TestNodePreloadPassesTheVitestEntry(t *testing.T) {
	preload := writeNodePreload(t)
	proj := copyFixtureProject(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	res := runVitestBin(t, preload, preloadRun{
		proj: proj, cacheDir: filepath.Join(filepath.Dir(proj), "cache"), tcPath: self,
		args: []string{"run"}, extraEnv: []string{envPrintEntry + "=1"},
	})
	entry, err := filepath.EvalSymlinks(filepath.Join(proj, "node_modules", ".bin", "vitest"))
	if err != nil {
		t.Fatal(err)
	}
	if res.exit != 0 || res.stdout != "entry="+entry {
		t.Fatalf("exit %d, got %q want entry=%s\n%s", res.exit, res.stdout, entry, res.stderr)
	}
}

func assertMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Errorf("%s has mode %o, want %o", path, got, want)
	}
}
