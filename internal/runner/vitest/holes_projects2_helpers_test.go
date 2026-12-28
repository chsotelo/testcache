package vitest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// proj2Case warms the cache on files, applies change and expects tc to fail like plain Vitest.
type proj2Case struct {
	// dir is the directory tc and Vitest start in, relative to the fixture copy.
	dir    string
	args   []string
	files  map[string]string
	change map[string]string
}

func (c proj2Case) setup(t *testing.T) string {
	t.Helper()
	projDir := setupFullFixtureCopy(t)
	for rel, content := range c.files {
		writeProjectFile(t, projDir, rel, content)
	}
	return filepath.Join(projDir, filepath.FromSlash(c.dir))
}

func proj2Plain(t *testing.T, dir string, args ...string) (int, string) {
	t.Helper()
	root := dir
	for !fileExists(filepath.Join(root, "node_modules", ".bin", "vitest")) {
		root = filepath.Dir(root)
	}
	cmd := exec.Command(filepath.Join(root, "node_modules", ".bin", "vitest"), append([]string{"run"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "TC_DISABLE=1", "NODE_OPTIONS=")
	out, err := cmd.CombinedOutput()
	if err == nil {
		return 0, string(out)
	}
	return 1, string(out)
}

// proj2PlainRelated runs "vitest related", whose subcommand proj2Plain cannot spell.
func proj2PlainRelated(t *testing.T, dir string, args ...string) (int, string) {
	t.Helper()
	cmd := exec.Command(filepath.Join(dir, "node_modules", ".bin", "vitest"), args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "TC_DISABLE=1", "NODE_OPTIONS=")
	out, err := cmd.CombinedOutput()
	if err == nil {
		return 0, string(out)
	}
	return 1, string(out)
}

func proj2TC(t *testing.T, dir string, args ...string) (int, string) {
	t.Helper()
	code, out, errOut := runVitestFixture(t, dir, false, args...)
	return code, out + errOut
}

// warm runs twice with nothing changed and returns what the second run printed.
func (c proj2Case) warm(t *testing.T, dir string) string {
	t.Helper()
	if code, out := proj2TC(t, dir, c.args...); code != 0 {
		t.Fatalf("cold run failed:\n%s", out)
	}
	code, out := proj2TC(t, dir, c.args...)
	if code != 0 {
		t.Fatalf("warm run failed:\n%s", out)
	}
	return out
}

func (c proj2Case) apply(t *testing.T, dir string) {
	t.Helper()
	for rel, content := range c.change {
		writeProjectFile(t, dir, rel, content)
	}
}

// run returns the output of the warm run so a caller can also require cache hits.
func (c proj2Case) run(t *testing.T) string {
	t.Helper()
	dir := c.setup(t)
	warm := c.warm(t, dir)
	t.Logf("warm:\n%s", proj2Tail(warm, 4))
	c.apply(t, dir)
	if code, out := proj2Plain(t, dir, c.args...); code == 0 {
		t.Fatalf("plain vitest still passes: the case proves nothing:\n%s", out)
	}
	code, out := proj2TC(t, dir, c.args...)
	if code == 0 {
		t.Fatalf("false pass: plain vitest fails and tc exits 0:\n%s", out)
	}
	return warm
}

func proj2Tail(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.Join(lines[max(len(lines)-n, 0):], "\n")
}

func proj2ListKey() string {
	if strings.HasPrefix(fixtureDirName(), "fixture-vitest3") {
		return "workspace"
	}
	return "projects"
}
