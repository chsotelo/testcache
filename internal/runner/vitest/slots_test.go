package vitest

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chsotelo/testcache/internal/config"
)

func TestSmallRunSlotEligibility(t *testing.T) {
	env := func(explicit bool, typecheck []string, noScope bool) *runEnv {
		e := &runEnv{
			proj: ProjectInfo{RepoRoot: "/p", ProjectRoot: "/p"},
			cfg:  config.Config{MaxConcurrentRuns: 1, MaxConcurrentRunsSet: explicit},
		}
		if !noScope {
			e.discovery = &discoveryMemo{scope: &discoveryScope{Projects: []scopeProject{{Root: ".", Typecheck: typecheck}}}}
		}
		return e
	}
	typePattern := []string{"**/*.{test,spec}-d.?(c|m)[jt]s?(x)"}
	one, six := []string{"/p/a.test.ts"}, []string{"/p/1", "/p/2", "/p/3", "/p/4", "/p/5", "/p/6"}
	cases := []struct {
		name  string
		env   *runEnv
		flags []string
		toRun []string
		want  bool
	}{
		{"one file", env(false, nil, false), nil, one, true},
		{"five files", env(false, nil, false), nil, six[:5], true},
		{"six files", env(false, nil, false), nil, six, false},
		{"explicit maxConcurrentRuns", env(true, nil, false), nil, one, false},
		{"--typecheck", env(false, nil, false), []string{"--typecheck"}, one, false},
		{"typecheck enabled, no type test in the run", env(false, typePattern, false), nil, one, true},
		{"a type test in the run", env(false, typePattern, false), nil, []string{"/p/src/a.test-d.ts"}, false},
		{"the config's include is unknown", env(false, nil, true), nil, one, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := mayUseSmallRunSlot(c.env, ParsedArgs{ForwardFlags: c.flags}, c.toRun); got != c.want {
				t.Fatalf("got %v, want %v", got, c.want)
			}
		})
	}
}

// Two real tc processes: a run of one file does not wait behind a full suite.
func TestVitestSmallRunDoesNotWaitBehindAFullSuite(t *testing.T) {
	tcBin := buildTcBinary(t)
	projDir, _ := setupFixtureCopy(t)
	started := filepath.Join(t.TempDir(), "started")
	for i := range smallRunFiles + 1 {
		writeProjectFile(t, projDir, fmt.Sprintf("tests/slow%d.test.ts", i), fmt.Sprintf(`import { writeFileSync } from 'node:fs';
import { it } from 'vitest';
it('takes long', async () => {
  writeFileSync(%q, 'x');
  await new Promise((done) => setTimeout(done, 8000));
}, 20000);
`, started))
	}
	var suiteOut strings.Builder
	suite := exec.Command(tcBin, "vitest", "run", "slow")
	suite.Dir, suite.Stdout, suite.Stderr = projDir, &suiteOut, &suiteOut
	if err := suite.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- suite.Wait() }()
	t.Cleanup(func() {
		_ = suite.Process.Signal(os.Interrupt)
		if err := <-done; err != nil {
			t.Logf("suite: %v", err)
		}
	})
	for deadline := time.Now().Add(30 * time.Second); readFileOrEmpty(started) == ""; time.Sleep(pollInterval) {
		if time.Now().After(deadline) {
			t.Fatal("the suite did not start")
		}
	}

	small := exec.Command(tcBin, "vitest", "run", "tests/a.test.ts")
	small.Dir = projDir
	out, err := small.CombinedOutput()
	if err != nil || strings.Contains(string(out), "queued") {
		t.Fatalf("small run: %v\n%s", err, out)
	}
	select {
	case err := <-done:
		done <- err
		t.Fatalf("the suite had already ended, nothing was shown: %v\n%s", err, out)
	default:
	}
	if err := <-done; err != nil {
		t.Fatalf("suite: %v\n%s", err, suiteOut.String())
	}
	done <- nil
}
