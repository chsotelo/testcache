package vitest

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chsotelo/testcache/internal/runlog"
	"github.com/chsotelo/testcache/internal/runner"
)

func TestIngestScriptEventsMergesRepeatsAndRejectsGarbage(t *testing.T) {
	path := filepath.Join(t.TempDir(), scriptEventsFile)
	lines := []string{
		`{"level":"warn","component":"js.worker","code":"coverage_unavailable","msg":"V8 coverage could not start","attrs":{"error":"inspector busy"}}`,
		`{"level":"warn","component":"js.worker","code":"coverage_unavailable","msg":"V8 coverage could not start","attrs":{"error":"inspector busy"}}`,
		`{"level":"warn","component":"js.worker","code":"coverage_unavailable","msg":"V8 coverage could not start","attrs":{"error":"other"}}`,
		`{"level":"loud","component":"core","code":"weird","msg":"m","attrs":{"n":3,"ok":true,"list":[1,2]}}`,
		`not json`,
		`{"level":"info","msg":"no code"}`,
		``,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	trace := runlog.NewTrace(runlog.Record{})
	var stderr bytes.Buffer
	ingestScriptEvents(runlog.NewLogger(trace, &stderr, false), path)

	events := trace.CopyRecord().Events
	if len(events) != 3 {
		t.Fatalf("want the merged coverage event, the odd one and the garbage report, got %+v", events)
	}
	if ev := events[0]; ev.Count != 3 || ev.Attrs["error"] != "inspector busy" || ev.Component != runlog.ComponentJSWorker {
		t.Fatalf("repeats merge by message and keep the first attributes: %+v", ev)
	}
	odd := events[1]
	if odd.Level != runlog.LevelWarn || odd.Component != "js.core" || odd.Attrs["n"] != "3" || odd.Attrs["ok"] != "true" || odd.Attrs["list"] != "[1,2]" {
		t.Fatalf("an unknown level is a warning and a script stays under js.*: %+v", odd)
	}
	if bad := events[2]; bad.Code != runlog.EventJSEventsUnreadable || bad.Attrs["lines"] != "2" {
		t.Fatalf("malformed lines are counted: %+v", bad)
	}
	if !strings.Contains(stderr.String(), "tc: warning: V8 coverage could not start (x3): inspector busy") {
		t.Fatalf("the merged warning is printed once with its count:\n%s", stderr.String())
	}
}

func TestIngestScriptEventsWithoutFileIsQuiet(t *testing.T) {
	trace := runlog.NewTrace(runlog.Record{})
	var stderr bytes.Buffer
	ingestScriptEvents(runlog.NewLogger(trace, &stderr, false), filepath.Join(t.TempDir(), "absent.jsonl"))
	if len(trace.CopyRecord().Events) != 0 || stderr.Len() != 0 {
		t.Fatalf("no file, no events: %+v %q", trace.CopyRecord().Events, stderr.String())
	}
}

// A script running inside Vitest reaches the run log through TESTCACHE_EVENTS_FILE: the event
// a test file writes there shows on stderr and lands in the record with tc's own.
func TestScriptEventsReachTheRunLog(t *testing.T) {
	projDir, _ := setupFixtureCopy(t)
	writeFixtureFile(t, filepath.Join(projDir, "tests", "a.test.ts"), `import { appendFileSync } from 'node:fs';
import { test, expect } from 'vitest';

test('reports', () => {
  appendFileSync(process.env.TESTCACHE_EVENTS_FILE!, JSON.stringify({
    level: 'warn', component: 'js.worker', code: 'probe', msg: 'probe event', attrs: { from: 'a.test.ts' },
  }) + '\n');
  expect(1).toBe(1);
});
`)
	trace := runlog.NewTrace(runlog.Record{Mode: runlog.ModeCache})
	code, _, stderr := runVitestWithOpts(t, runner.RunOptions{WorkDir: projDir, NoRevalidate: true, Trace: trace, Args: []string{"tests/a.test.ts"}})
	if code != 0 {
		t.Fatalf("run failed with %d: %s", code, stderr)
	}
	if !strings.Contains(stderr, "tc: warning: probe event") {
		t.Fatalf("the script event must be printed:\n%s", stderr)
	}
	rec := trace.CopyRecord()
	var found bool
	for _, ev := range rec.Events {
		if ev.Code == "probe" && ev.Component == runlog.ComponentJSWorker && ev.Attrs["from"] == "a.test.ts" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the script event must be recorded: %+v", rec.Events)
	}
	if rec.Env.Vitest == "" || rec.Env.Node == "" {
		t.Fatalf("the record must name the toolchain: %+v", rec.Env)
	}
}
