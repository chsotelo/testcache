package vitest

import (
	"os"
	"path/filepath"
	"testing"
)

// writeLauncher lays out a checkout whose node_modules/.bin/vitest is a shell script.
func writeLauncher(t *testing.T, script func(root string) string) ProjectInfo {
	t.Helper()
	root := resolveRealPath(t.TempDir())
	bin := filepath.Join(root, "node_modules", ".bin", "vitest")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte(script(root)), 0o755); err != nil {
		t.Fatal(err)
	}
	return ProjectInfo{RepoRoot: root, VitestBin: bin, VitestPkgDir: filepath.Join(root, "node_modules", "vitest")}
}

func TestLauncherIdentity(t *testing.T) {
	shim := func(root string) string {
		return "#!/bin/sh\nexport NODE_PATH=\"" + root + "/node_modules/.pnpm/node_modules\"\nexec node \"$basedir/../vitest/vitest.mjs\" \"$@\"\n"
	}
	first, other := writeLauncher(t, shim), writeLauncher(t, shim)
	if a, b := launcherIdentity(first), launcherIdentity(other); a == "" || a != b {
		t.Fatalf("the same shim in two checkouts must give one identity: %q, %q", a, b)
	}
	failing := writeLauncher(t, func(string) string { return "#!/bin/sh\nexit 3\n" })
	if launcherIdentity(failing) == launcherIdentity(first) {
		t.Fatal("another program must change the identity")
	}

	// npm and yarn link to the package's own entry, which the version already covers.
	entry := filepath.Join(first.VitestPkgDir, "vitest.mjs")
	if err := os.MkdirAll(first.VitestPkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(entry, []byte("//"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(first.VitestBin); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", "vitest", "vitest.mjs"), first.VitestBin); err != nil {
		t.Fatal(err)
	}
	if got := launcherIdentity(first); got != "" {
		t.Fatalf("a link into the package must not change the key: %q", got)
	}
}
