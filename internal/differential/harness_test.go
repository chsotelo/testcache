// Package differential compares tc with plain Vitest on random projects under random edits.
package differential

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	// testBuildFlags mirrors the one of the vitest package: the freshness margin is zero.
	testBuildFlags = "-ldflags=-X github.com/chsotelo/testcache/internal/runner/vitest.freshInputMarginOverride=0s"
	runTimeout     = 2 * time.Minute
)

var (
	tcBinary string
	failLine = regexp.MustCompile(`(?m)^\s*FAIL\s+(?:\|([^|]+)\|\s+)?(\S+?\.test\.[a-z]+)`)
	summary  = regexp.MustCompile(`(?m)^tc: (\d+) files?, (\d+) cached, (\d+) run`)
)

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "tc-diff-bin-")
	if err != nil {
		panic(err)
	}
	tcBinary = filepath.Join(dir, "tc")
	build := exec.Command("go", "build", testBuildFlags, "-o", tcBinary, "../../cmd/tc")
	build.Stdout, build.Stderr = os.Stdout, os.Stderr
	code := 1
	if err := build.Run(); err == nil {
		code = m.Run()
	}
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

type sandbox struct {
	dir, cache, userCfg string
	fixture             string
}

func newSandbox(t *testing.T) *sandbox {
	t.Helper()
	fixture := os.Getenv("TC_TEST_FIXTURE")
	if fixture == "" {
		fixture = "fixture-vitest"
	}
	modules, err := filepath.Abs(filepath.Join("..", "..", "testdata", fixture, "node_modules"))
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := &sandbox{
		dir:     filepath.Join(root, "proj"),
		cache:   filepath.Join(root, "cache"),
		userCfg: filepath.Join(root, "usercfg"),
		fixture: fixture,
	}
	// A real node_modules of links, so a project can add its own fake package.
	entries, err := os.ReadDir(modules)
	if err != nil {
		t.Fatalf("fixture node_modules (run npm ci in testdata/%s): %v", fixture, err)
	}
	own := filepath.Join(s.dir, "node_modules")
	mustDo(t, os.MkdirAll(own, 0o755), os.MkdirAll(s.cache, 0o755), os.MkdirAll(s.userCfg, 0o755))
	for _, e := range entries {
		// The caches of Vite and Vitest belong to one project.
		if strings.HasPrefix(e.Name(), ".") && e.Name() != ".bin" && e.Name() != ".package-lock.json" {
			continue
		}
		mustDo(t, os.Symlink(filepath.Join(modules, e.Name()), filepath.Join(own, e.Name())))
	}
	for name := range fakePackage {
		p := filepath.Join(own, "tcfake", name)
		mustDo(t, os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(fakePackage[name]), 0o644))
	}
	mustDo(t, os.WriteFile(filepath.Join(s.userCfg, "testcache.json"), []byte(`{"revalidateRate":0}`), 0o644))
	return s
}

var fakePackage = map[string]string{
	"package.json": `{"name":"tcfake","version":"1.0.0","type":"module","main":"index.js"}`,
	"index.js":     "export const fake = 'real';\n",
}

func mustDo(t *testing.T, errs ...error) {
	t.Helper()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
}

// environ is the parent environment without anything that changes how tc or Vitest behave.
func (s *sandbox) environ(extra []string) []string {
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		switch {
		case strings.HasPrefix(name, "TC_"), strings.HasPrefix(name, "TESTCACHE_"),
			strings.HasPrefix(name, "VITE"), strings.HasPrefix(name, "CLAUDE"),
			name == "NODE_OPTIONS", name == "AI_AGENT", name == "NODE_ENV", name == "FORCE_COLOR":
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "CI=true", "NO_COLOR=1", "NODE_OPTIONS=",
		"TESTCACHE_DIR="+s.cache, "TESTCACHE_CONFIG_DIR="+s.userCfg)
	return append(env, extra...)
}

type result struct {
	code   int
	output string
}

func (s *sandbox) exec(t *testing.T, env []string, name string, args ...string) result {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), runTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = s.dir
	cmd.Env = s.environ(env)
	cmd.WaitDelay = 10 * time.Second
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("timeout running %s %v:\n%s", name, args, out)
	}
	if err == nil {
		return result{0, string(out)}
	}
	if cmd.ProcessState == nil {
		t.Fatalf("cannot run %s: %v", name, err)
	}
	return result{cmd.ProcessState.ExitCode(), string(out)}
}

func (s *sandbox) tc(t *testing.T, env, args []string) result {
	t.Helper()
	return s.exec(t, env, tcBinary, append([]string{"vitest"}, args...)...)
}

func (s *sandbox) vitest(t *testing.T, env, args []string) result {
	t.Helper()
	// Vitest 5 keeps transforms on disk, keyed on the source alone: a changed tsconfig or a
	// new shadowing file would not reach the oracle.
	mustDo(t, os.RemoveAll(filepath.Join(s.dir, "node_modules", ".vitest-cache")))
	bin := filepath.Join(s.dir, "node_modules", ".bin", "vitest")
	return s.exec(t, append([]string{"TC_DISABLE=1"}, env...), bin, args...)
}

// failures is the sorted set of failing "project|file" pairs a run printed.
func failures(results ...result) []string {
	set := map[string]bool{}
	for _, r := range results {
		for _, m := range failLine.FindAllStringSubmatch(r.output, -1) {
			set[strings.TrimSpace(m[1])+"|"+m[2]] = true
		}
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func ranCount(r result) (total, ran int, ok bool) {
	m := summary.FindStringSubmatch(r.output)
	if m == nil {
		return 0, 0, false
	}
	total, _ = strconv.Atoi(m[1])
	ran, _ = strconv.Atoi(m[3])
	return total, ran, true
}

// sync makes the project on disk equal to the rendered tree, touching only what differs.
func (s *sandbox) sync(t *testing.T, old, next tree) {
	t.Helper()
	for _, p := range sortedKeys(old.files) {
		if _, ok := next.files[p]; !ok {
			s.remove(t, p)
		}
	}
	for _, p := range sortedKeys(old.links) {
		if next.links[p] != old.links[p] {
			s.remove(t, p)
		}
	}
	for _, p := range sortedKeys(next.files) {
		if prev, ok := old.files[p]; ok && prev == next.files[p] {
			continue
		}
		full := filepath.Join(s.dir, p)
		mustDo(t, os.MkdirAll(filepath.Dir(full), 0o755), os.WriteFile(full, []byte(next.files[p]), 0o644))
	}
	for _, p := range sortedKeys(next.links) {
		if next.links[p] == old.links[p] {
			continue
		}
		full := filepath.Join(s.dir, p)
		mustDo(t, os.MkdirAll(filepath.Dir(full), 0o755), os.Symlink(next.links[p], full))
	}
}

// remove deletes a file and the directories it leaves empty, as a checkout would.
func (s *sandbox) remove(t *testing.T, rel string) {
	t.Helper()
	full := filepath.Join(s.dir, rel)
	mustDo(t, os.Remove(full))
	for d := filepath.Dir(full); d != s.dir; d = filepath.Dir(d) {
		if os.Remove(d) != nil {
			return
		}
	}
}

// keep copies the project of a failed seed somewhere that outlives the test.
func (s *sandbox) keep(seed uint64) string {
	dst, err := os.MkdirTemp("", fmt.Sprintf("tc-diff-fail-%d-", seed))
	if err != nil {
		return err.Error()
	}
	err = filepath.WalkDir(s.dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(s.dir, p)
		to := filepath.Join(dst, rel)
		switch {
		case d.Name() == "node_modules":
			return filepath.SkipDir
		case d.IsDir():
			return os.MkdirAll(to, 0o755)
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(target, to)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(to, data, 0o644)
	})
	if err != nil {
		return dst + " (incomplete: " + err.Error() + ")"
	}
	return dst
}
