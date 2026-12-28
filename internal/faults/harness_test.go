// Package faults_test drives a built tc binary against real Vitest while things go wrong:
// full disks, signals, damaged caches. TC_FAULTS_LONG=1 runs the longer loops.
package faults_test

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	envLong    = "TC_FAULTS_LONG"
	envFixture = "TC_TEST_FIXTURE"
	runTimeout = 90 * time.Second
	// vitestSlots bounds how many parallel tests run Vitest at once.
	vitestSlots = 2
	noMargin    = "-ldflags=-X github.com/chsotelo/testcache/internal/runner/vitest.freshInputMarginOverride=0s"
)

var (
	tcBinary string
	slots    = make(chan struct{}, vitestSlots)
)

func TestMain(m *testing.M) {
	os.Exit(runMain(m))
}

func runMain(m *testing.M) int {
	dir, err := os.MkdirTemp("", "tc-faults-bin-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer func() { _ = os.RemoveAll(dir) }()
	tcBinary = filepath.Join(dir, "tc")
	build := exec.Command("go", "build", noMargin, "-o", tcBinary, "./cmd/tc")
	build.Dir = filepath.Join("..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "go build: %v\n%s", err, out)
		return 1
	}
	return m.Run()
}

func long() bool { return os.Getenv(envLong) == "1" }

func parallel(t *testing.T) {
	t.Helper()
	t.Parallel()
	slots <- struct{}{}
	t.Cleanup(func() { <-slots })
}

// project is a private copy of a fixture with its own cache and user config.
type project struct {
	t                        *testing.T
	root, dir, cache, config string
	env                      []string
}

func fixtureDir(t *testing.T) string {
	t.Helper()
	name := os.Getenv(envFixture)
	if name == "" {
		name = "fixture-vitest"
	}
	dir, err := filepath.Abs(filepath.Join("..", "..", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "node_modules", "vitest", "vitest.mjs")); err != nil {
		t.Skipf("fixture dependencies are not installed: %v", err)
	}
	return dir
}

func newProject(t *testing.T) *project {
	t.Helper()
	fixture := fixtureDir(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := &project{t: t, root: root, dir: filepath.Join(root, "proj"),
		cache: filepath.Join(root, "cache"), config: filepath.Join(root, "config")}
	for _, rel := range []string{"vitest.config.ts", "src/usedByA.ts", "src/usedByB.ts", "src/onlyImported.ts", "tests/a.test.ts", "tests/b.test.ts"} {
		data, err := os.ReadFile(filepath.Join(fixture, rel))
		if err != nil {
			t.Fatal(err)
		}
		p.write(rel, string(data))
	}
	p.write("package.json", `{"name":"fixture-faults","private":true,"type":"module"}`)
	p.linkModules(fixture)
	// A sampled revalidation would turn a hit into a run at random.
	writeFile(t, filepath.Join(p.config, "config.json"), `{"revalidateRate":0}`)
	p.env = append(os.Environ(),
		"TESTCACHE_DIR="+p.cache, "TESTCACHE_CONFIG_DIR="+p.config,
		"TC_DISABLE=", "TC_INVOKED_BY=", "CI=1", "NO_COLOR=1")
	return p
}

func (p *project) linkModules(fixture string) {
	p.t.Helper()
	modules := filepath.Join(p.dir, "node_modules")
	if err := os.MkdirAll(filepath.Join(modules, ".bin"), 0o755); err != nil {
		p.t.Fatal(err)
	}
	for link, target := range map[string]string{
		filepath.Join(modules, "vitest"):         filepath.Join(fixture, "node_modules", "vitest"),
		filepath.Join(modules, "vite"):           filepath.Join(fixture, "node_modules", "vite"),
		filepath.Join(modules, ".bin", "vitest"): filepath.Join("..", "vitest", "vitest.mjs"),
	} {
		if err := os.Symlink(target, link); err != nil {
			p.t.Fatal(err)
		}
	}
}

func writeFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (p *project) write(rel, data string) {
	p.t.Helper()
	writeFile(p.t, filepath.Join(p.dir, rel), data)
}

// failSwitch returns a path outside the repository, which tc does not track. A test that fails
// once it exists changes its result with nothing tc can see, however slow the machine is.
func (p *project) failSwitch() (path string, flip func()) {
	path = filepath.Join(p.root, "fail-switch")
	return path, func() { writeFile(p.t, path, "") }
}

func (p *project) remove(rel string) {
	p.t.Helper()
	if err := os.RemoveAll(filepath.Join(p.dir, rel)); err != nil {
		p.t.Fatal(err)
	}
}

const brokenB = "export function multiply(a: number, b: number): number {\n  return a + b;\n}\n"

// breakSource makes tests/b.test.ts fail and returns what undoes it.
func (p *project) breakSource() (restore func()) {
	p.t.Helper()
	path := filepath.Join(p.dir, "src", "usedByB.ts")
	original, err := os.ReadFile(path)
	if err != nil {
		p.t.Fatal(err)
	}
	p.write("src/usedByB.ts", brokenB)
	return func() { p.write("src/usedByB.ts", string(original)) }
}

type result struct {
	code int
	out  string
}

func (r result) tail() string {
	const size = 3000
	if len(r.out) > size {
		return r.out[len(r.out)-size:]
	}
	return r.out
}

// setCache moves TESTCACHE_DIR.
func (p *project) setCache(dir string) {
	p.cache = dir
	p.env = append(p.env, "TESTCACHE_DIR="+dir)
}

func (p *project) command(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.Dir = p.dir
	cmd.Env = p.env
	return cmd
}

func (p *project) tcCmd(args ...string) *exec.Cmd {
	return p.command(tcBinary, args...)
}

func (p *project) plainCmd() *exec.Cmd {
	return p.command(filepath.Join(p.dir, "node_modules", ".bin", "vitest"), "run")
}

// plain runs Vitest without tc.
func (p *project) plain() result {
	p.t.Helper()
	return p.start(p.plainCmd()).wait()
}

// tc runs "tc vitest run" and checks that it left no process and no lock behind.
func (p *project) tc() result {
	p.t.Helper()
	return p.start(p.tcCmd("vitest", "run")).wait()
}

// same runs tc and fails when its exit code is not want, the one plain Vitest gives.
func (p *project) same(want int, what string) result {
	p.t.Helper()
	got := p.tc()
	if got.code != want {
		p.t.Fatalf("%s: tc exit %d, plain vitest exit %d\n%s", what, got.code, want, got.tail())
	}
	return got
}

// recovered checks the runs after a fault: the normal project passes, and a broken source
// fails as it does without tc.
func (p *project) recovered() {
	p.t.Helper()
	p.same(0, "run after the fault")
	restore := p.breakSource()
	defer restore()
	p.same(1, "broken source after the fault")
}

type running struct {
	p       *project
	cmd     *exec.Cmd
	out     *bytes.Buffer
	done    chan error
	watched *groups
}

// start launches cmd as the leader of its own group and records every group under it.
func (p *project) start(cmd *exec.Cmd) *running {
	p.t.Helper()
	r := &running{p: p, cmd: cmd, out: &bytes.Buffer{}, done: make(chan error, 1)}
	cmd.Stdout, cmd.Stderr = r.out, r.out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// A leftover process holding the output pipe must not hang the test: it is found below.
	cmd.WaitDelay = 3 * time.Second
	if err := cmd.Start(); err != nil {
		p.t.Fatalf("start %s: %v", cmd.Path, err)
	}
	r.watched = watchGroups(cmd.Process.Pid)
	p.t.Cleanup(r.watched.kill)
	go func() { r.done <- cmd.Wait() }()
	return r
}

func (r *running) signal(sig syscall.Signal) {
	_ = r.cmd.Process.Signal(sig)
}

// finished waits for the process and returns its result, without any check.
func (r *running) finished() result {
	r.p.t.Helper()
	var err error
	select {
	case err = <-r.done:
	case <-time.After(runTimeout):
		r.watched.kill()
		killed := <-r.done
		r.p.t.Fatalf("%v did not finish in %s (%v)\n%s", r.cmd.Args, runTimeout, killed, r.out)
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) && !errors.Is(err, exec.ErrWaitDelay) {
		r.p.t.Fatalf("wait %v: %v", r.cmd.Args, err)
	}
	return result{code: exitCode(r.cmd.ProcessState), out: r.out.String()}
}

func (r *running) wait() result {
	r.p.t.Helper()
	res := r.finished()
	if left := r.watched.leftovers(); left != "" {
		r.watched.kill()
		r.p.t.Fatalf("processes left alive after %v:\n%s\n%s", r.cmd.Args, left, res.tail())
	}
	r.p.checkLocksFree()
	return res
}

func exitCode(state *os.ProcessState) int {
	if ws, ok := state.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return state.ExitCode()
}

// waitFile waits until a test has written its marker, or the run ends without it.
func (r *running) waitFile(path string) {
	r.p.t.Helper()
	deadline := time.Now().Add(runTimeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		select {
		case err := <-r.done:
			r.done <- err
			r.p.t.Fatalf("run ended before %s was written: %v\n%s", path, err, r.out)
		case <-time.After(10 * time.Millisecond):
		}
	}
	r.p.t.Fatalf("%s never appeared", path)
}

// slowTest adds a test that writes a marker once it runs and then takes d.
func (p *project) slowTest(d time.Duration) (marker string) {
	p.t.Helper()
	marker = filepath.Join(p.root, "running.marker")
	p.write("tests/slow.test.ts", fmt.Sprintf(`import { writeFileSync } from 'node:fs';
import { it } from 'vitest';

it('takes a while', async () => {
  writeFileSync(%q, 'x');
  await new Promise((done) => setTimeout(done, %d));
}, %d);
`, marker, d.Milliseconds(), (d+30*time.Second).Milliseconds()))
	return marker
}

// files lists the regular files under the cache that keep accepts.
func (p *project) files(keep func(rel string) bool) []string {
	p.t.Helper()
	var out []string
	_ = filepath.WalkDir(p.cache, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if rel, err := filepath.Rel(p.cache, path); err == nil && keep(filepath.ToSlash(rel)) {
			out = append(out, path)
		}
		return nil
	})
	return out
}

func inDir(sub string) func(string) bool {
	return func(rel string) bool { return strings.Contains("/"+rel, "/"+sub+"/") }
}
