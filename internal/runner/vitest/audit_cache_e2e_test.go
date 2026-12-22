package vitest

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chsotelo/testcache/internal/runlog"
	"github.com/chsotelo/testcache/internal/runner"
)

const envFailFlag = "TC_AUDIT_FAIL_FLAG_DIR"

// failFlag returns a switch the tests below read: a fixed variable naming a directory, whose
// content tc does not track.
func failFlag(t *testing.T) (set func(bool)) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv(envFailFlag, dir)
	marker := filepath.Join(dir, "fail")
	return func(on bool) {
		if !on {
			_ = os.Remove(marker)
			return
		}
		if err := os.WriteFile(marker, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// failIfFlagged is a line of test source that fails while the switch is on. The flag is read
// through a spawn-free, untracked route: process.report is not observed by tc.
const failIfFlagged = "const flagged = (process as any).binding('fs').internalModuleStat(process.env.TC_AUDIT_FAIL_FLAG_DIR + '/fail') === 0;\n"

func TestVitestFailureOfAHeldBackHitDropsAndQuarantinesIt(t *testing.T) {
	set := failFlag(t)
	projDir := setupFullFixtureCopy(t)
	list := "projects"
	if strings.HasPrefix(fixtureDirName(), "fixture-vitest3") {
		list = "workspace"
	}
	writeProjectFile(t, projDir, "held/held.config.ts", `import { defineConfig } from 'vitest/config';
export default defineConfig({ test: { `+list+`: [
  { test: { name: 'alpha', include: ['held/*.spec.ts'] }, define: { __TC_PROJECT__: '"alpha"' } },
  { test: { name: 'beta', include: ['held/*.spec.ts'] }, define: { __TC_PROJECT__: '"beta"' } },
] } });
`)
	writeProjectFile(t, projDir, "held/beta.txt", "1\n")
	writeProjectFile(t, projDir, "held/both.spec.ts", `import { readFileSync } from 'node:fs';
import { expect, it } from 'vitest';
declare const __TC_PROJECT__: string;
`+failIfFlagged+`it('runs in both', async () => {
  if (__TC_PROJECT__ === 'beta') readFileSync('held/beta.txt');
  if (__TC_PROJECT__ === 'alpha') expect(flagged).toBe(false);
});
`)
	args := []string{"--config", "held/held.config.ts"}
	run := func() (int, string, runlog.Record) {
		trace := runlog.NewTrace(runlog.Record{})
		code, out, _ := runVitestWithOpts(t, runner.RunOptions{WorkDir: projDir, Args: args, NoRevalidate: true, Trace: trace})
		return code, out, trace.CopyRecord()
	}
	if code, out, _ := run(); code != 0 {
		t.Fatalf("cold run: code=%d\n%s", code, out)
	}
	if _, out, _ := run(); !strings.Contains(out, "2 files, 2 cached, 0 run") {
		t.Skipf("the pairs were not both cached:\n%s", out)
	}

	// Only beta misses; Vitest runs the file in alpha too, where it now fails.
	writeProjectFile(t, projDir, "held/beta.txt", "2\n")
	set(true)
	code, out, rec := run()
	if code == 0 {
		t.Fatalf("the failure must reach the exit code:\n%s", out)
	}
	if rec.Files.Cached != 0 || rec.Files.Run != 2 || !strings.Contains(out, "0 cached, 2 run") {
		t.Fatalf("a pair run again counts as run in the log and the summary: %+v\n%s", rec.Files, out)
	}
	entries, err := New().ListQuarantine(projDir)
	if err != nil || len(entries) != 1 || entries[0].TestFile != "[alpha] held/both.spec.ts" {
		t.Fatalf("quarantine = %+v err=%v", entries, err)
	}

	set(false)
	// The quarantined pair runs, and its path runs in both projects: both count as run.
	if code, out, _ := run(); code != 0 || !strings.Contains(out, "0 cached, 2 run") {
		t.Fatalf("alpha must run uncached: code=%d\n%s", code, out)
	}
	set(true)
	if code, out, _ := run(); code == 0 {
		t.Fatalf("stale pass replayed for a quarantined project pair:\n%s", out)
	}
	set(false)
	if _, ok, err := New().ClearQuarantine(projDir, "[alpha] held/both.spec.ts"); !ok || err != nil {
		t.Fatalf("clear by project and file: ok=%v err=%v", ok, err)
	}
}

// A test that changes its own dependency and then fails: the failure says nothing about the
// cached pass, which was stored under the old content.
func TestVitestFailureWithChangedInputsIsInconclusive(t *testing.T) {
	set := failFlag(t)
	projDir, _ := setupFixtureCopy(t)
	writeProjectFile(t, projDir, "src/moving.ts", "export const value = 1;\n")
	const rel = "tests/moving.test.ts"
	writeProjectFile(t, projDir, rel, `import { writeFileSync } from 'node:fs';
import { expect, it } from 'vitest';
import { value } from '../src/moving.js';
`+failIfFlagged+`it('edits its dependency while failing', () => {
  if (flagged) writeFileSync('src/moving.ts', 'export const value = 2;\\n');
  expect(flagged).toBe(false);
  expect(value).toBeGreaterThan(0);
});
`)
	restore := func() { writeProjectFile(t, projDir, "src/moving.ts", "export const value = 1;\n") }
	assertVitestSummary(t, projDir, "tc: 1 file, 0 cached, 1 run", rel)
	assertVitestSummary(t, projDir, "tc: 1 file, 1 cached, 0 run", rel, string(tcFlagNoRevalidate))

	set(true)
	rep, code, out, _ := runVerifyWithOpts(t, runner.RunOptions{WorkDir: projDir, Args: []string{rel}})
	if code == 0 || len(rep.StaleFiles) != 0 || len(rep.Inconclusive) != 1 {
		t.Fatalf("verify: code=%d report=%+v\n%s", code, rep, out)
	}
	assertNothingQuarantined(t, projDir)

	set(false)
	restore()
	time.Sleep(50 * time.Millisecond)
	assertVitestSummary(t, projDir, "tc: 1 file, 0 cached, 1 run", rel)
	set(true)
	code, out, _ = runVitestWithOpts(t, runner.RunOptions{WorkDir: projDir, Args: []string{rel}, RandFloat64: func() float64 { return 0 }})
	if code == 0 {
		t.Fatalf("revalidation failure must reach the exit code:\n%s", out)
	}
	assertNothingQuarantined(t, projDir)
}

func assertNothingQuarantined(t *testing.T, projDir string) {
	t.Helper()
	if q, err := New().ListQuarantine(projDir); err != nil || len(q) != 0 {
		t.Fatalf("healthy test quarantined: %+v err=%v", q, err)
	}
}

func TestVitestEnvValuesNeverReachTheCache(t *testing.T) {
	projDir, cacheDir := setupFixtureCopy(t)
	const secret = "hunter2-very-secret-value"
	t.Setenv("TC_AUDIT_SECRET", secret)
	t.Setenv("VITE_AUDIT_SECRET", secret)
	writeProjectFile(t, projDir, "tests/env-copy.test.ts", `import { expect, it } from 'vitest';
it('copies the environment', () => {
  const copy = { ...process.env };
  expect(copy.TC_AUDIT_SECRET?.length).toBeGreaterThan(0);
});
`)
	assertVitestSummary(t, projDir, "tc: 3 files, 0 cached, 3 run")
	assertVitestSummary(t, projDir, "tc: 3 files, 3 cached, 0 run", string(tcFlagNoRevalidate))
	err := filepath.WalkDir(cacheDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		data, err := os.ReadFile(p)
		if strings.Contains(string(data), secret) {
			t.Errorf("an environment value was written to %s", p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TC_AUDIT_SECRET", secret+"-changed")
	assertExplainContains(t, projDir, "tests/env-copy.test.ts", "env var changed: TC_AUDIT_SECRET")
	entries := mustExplain(t, projDir, "tests/env-copy.test.ts")
	if strings.Contains(entries[0].Reason, "hunter2") || strings.Contains(entries[0].Reason, "hmac:") {
		t.Fatalf("explain shows a value: %s", entries[0].Reason)
	}
}

func TestVitestUnwritableCacheStillRunsTheTests(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permissions do not bind root")
	}
	projDir, cacheDir := setupFixtureCopy(t)
	locked := filepath.Join(cacheDir, "ro")
	if err := os.MkdirAll(locked, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	t.Setenv("TESTCACHE_DIR", filepath.Join(locked, "cache"))
	var out, errOut strings.Builder
	code, err := New().RunTests(context.Background(), runner.RunOptions{WorkDir: projDir, Args: []string{"run"}, Stdout: &out, Stderr: &errOut})
	if code != 0 || err != nil || !strings.Contains(out.String(), "2 passed") {
		t.Fatalf("code=%d err=%v\n%s%s", code, err, out.String(), errOut.String())
	}
}
