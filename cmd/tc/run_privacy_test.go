package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chsotelo/testcache/internal/runlog"
	"github.com/chsotelo/testcache/internal/runner"
)

// A panic during `tc verify` means nothing was verified: a passing suite must not turn that
// into exit 0, whether Vitest had already answered or not.
func TestPanicNeverPassesVerify(t *testing.T) {
	for name, answered := range map[string]bool{"before vitest": false, "while comparing": true} {
		t.Run(name, func(t *testing.T) {
			p := newFakeProject(t, 0)
			code := executeLoggedRun(runInvocation{
				command: cmdVerify, label: "tc verify", mode: runlog.ModeVerify, workDir: p.dir, noCache: true,
				stdout: &p.stdout, stderr: &p.stderr,
				execute: func(_ context.Context, opts runner.RunOptions) (int, error) {
					if answered {
						opts.Trace.SetVitestExit(0)
					}
					panic("boom")
				},
			})
			if code != exitCodeFailure || !strings.Contains(p.stderr.String(), "NOT verified") {
				t.Fatalf("exit %d\n%s", code, p.stderr.String())
			}
			if _, err := os.Stat(p.argsFile); !os.IsNotExist(err) {
				t.Fatal("plain vitest cannot stand in for a verification")
			}
		})
	}
}

func TestRunLogMasksSecretsAndIsPrivate(t *testing.T) {
	p := newFakeProject(t, 0)
	// A cache directory an older tc made, readable by everyone.
	if err := os.MkdirAll(p.cacheDir, 0o755); err != nil {
		t.Fatal(err)
	}
	live := filepath.Join(p.cacheDir, runlog.FileName)
	writeFile(t, live+".1", "{}\n", 0o644)
	writeFile(t, live, "", 0o644)

	p.invoke([]string{"--api-token", "hunter2", "API_KEY=hunter3", "tests/a.test.ts"},
		func(context.Context, runner.RunOptions) (int, error) { return 0, nil })

	runs := p.readLog(t)
	got := strings.Join(runs[len(runs)-1].Record.Argv, " ")
	if got != "tc vitest --api-token *** API_KEY=*** tests/a.test.ts" {
		t.Fatalf("unexpected argv: %q", got)
	}
	assertMode(t, p.cacheDir, 0o700)
	for _, path := range []string{live, live + ".1", filepath.Join(p.cacheDir, "runs.lock")} {
		assertMode(t, path, 0o600)
	}
}

// The helper gets the line on stdin: an argument list has a size limit and shows in ps.
func TestAlertLineIsNotOnTheCommandLine(t *testing.T) {
	p := newFakeProject(t, 0)
	root := filepath.Dir(p.dir)
	argsOut := filepath.Join(root, "helper-args")
	writeFile(t, filepath.Join(root, "usercfg", "config.json"),
		`{"alertCommand": "ps -ww -o args= -p $PPID > '`+argsOut+`.tmp'; mv '`+argsOut+`.tmp' '`+argsOut+`'"}`, 0o644)
	p.invoke(nil, func(_ context.Context, opts runner.RunOptions) (int, error) {
		opts.Trace.AddAnomaly(runlog.AnomalyStaleEntry, "stale-marker")
		return 0, nil
	})
	var args []byte
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if data, err := os.ReadFile(argsOut); err == nil {
			args = data
			break
		}
	}
	if !strings.Contains(string(args), string(cmdAlertExec)) || strings.Contains(string(args), "stale-marker") {
		t.Fatalf("unexpected helper command line: %q", args)
	}
}

func TestLogErrorsListsWhatDoctorCounts(t *testing.T) {
	p := newFakeProject(t, 0)
	p.invoke(nil, func(context.Context, runner.RunOptions) (int, error) {
		return 2, runner.MarkUsageError(os.ErrInvalid)
	})
	p.invoke(nil, func(context.Context, runner.RunOptions) (int, error) { return 0, nil })

	check := checkRunLog(doctorScene{cacheDir: p.cacheDir})
	if check.level != doctorWarn || !strings.Contains(check.detail, "tc log --errors") {
		t.Fatalf("unexpected check: %+v", check)
	}
	p.stdout.Reset()
	if code := runCLI([]string{"log", "--errors", "--json"}, p.dir, &p.stdout, &p.stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, p.stderr.String())
	}
	if lines := strings.Count(p.stdout.String(), "\n"); lines != 1 || !strings.Contains(p.stdout.String(), `"tc_exit":2`) {
		t.Fatalf("want the one failed run, got %q", p.stdout.String())
	}
}
