package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/chsotelo/testcache/internal/runlog"
)

// A project whose test files Vitest cannot list still gets its test run, from plain Vitest,
// and the log says why without calling it a failure of tc.
func TestDiscoveryFailureIsLoggedAsTheProjectsProblem(t *testing.T) {
	p := newFakeProject(t, 0)
	script := "#!/bin/sh\nif [ \"$1\" = list ]; then\n" +
		"  echo \"(node:1) Warning: The 'NO_COLOR' env is ignored\" >&2\n" +
		"  echo 'Error: Cannot find package vitest/config' >&2\n  exit 1\nfi\n" +
		"printf '%s\\n' \"$@\" > '" + p.argsFile + "'\nexit 0\n"
	writeFile(t, filepath.Join(p.dir, "node_modules", ".bin", "vitest"), script, 0o755)
	writeFile(t, filepath.Join(p.dir, "package.json"), `{"name":"p"}`, 0o644)
	writeFile(t, filepath.Join(p.dir, "node_modules", "vitest", "package.json"), `{"name":"vitest","version":"4.0.0"}`, 0o644)
	writeFile(t, filepath.Join(p.dir, "a.test.ts"), "\n", 0o644)

	if code := runCLI([]string{"vitest", "run"}, p.dir, &p.stdout, &p.stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, p.stderr.String())
	}
	if got := p.readVitestArgs(t); got != "run" {
		t.Fatalf("plain Vitest must run with the same arguments, got %q", got)
	}
	rec := p.readOnlyRun(t)
	if rec.Mode != runlog.ModePassthrough || rec.Error != "" || rec.HasAnomaly(runlog.AnomalyInternalError) {
		t.Fatalf("a project problem is not an error of tc: %+v", rec)
	}
	if !rec.HasAnomaly(runlog.AnomalyDiscoveryFailed) || rec.Anomalies[0].Detail != "Error: Cannot find package vitest/config" {
		t.Fatalf("the anomaly must carry the real cause: %+v", rec.Anomalies)
	}
	if rec.VitestExit == nil || *rec.VitestExit != 0 {
		t.Fatalf("vitest_exit must be recorded: %+v", rec)
	}
}

func writeFile(t *testing.T, path, content string, perm os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), perm); err != nil {
		t.Fatal(err)
	}
}
