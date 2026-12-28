package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/chsotelo/testcache/internal/runlog"
)

// writeReportLog points the cache root at a temp dir and appends the records to its log.
func writeReportLog(t *testing.T, records ...runlog.Record) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("TESTCACHE_DIR", dir)
	log := runlog.OpenLog(dir)
	for _, r := range records {
		line, err := runlog.EncodeLine(r)
		if err != nil {
			t.Fatal(err)
		}
		if err := log.AppendLine(line); err != nil {
			t.Fatal(err)
		}
	}
}

func reportRecord() runlog.Record {
	return runlog.Record{
		SchemaVersion: runlog.SchemaVersion, Time: "2026-01-02T03:04:05.000Z", Mode: runlog.ModeCache,
		RepoRoot: "/private/work/demo|app", Argv: []string{"tc", "vitest", "argv-marker"},
		PhasesMs: runlog.PhaseDurations{LockWait: 2000},
		Files:    runlog.FileCounts{Discovered: 1, Run: 1, Uncacheable: 1},
		Events: []runlog.Event{{
			Code: runlog.EventUncacheablePass, Count: 1,
			Attrs: map[string]string{"reason": "spawned a process: a|b\x1b[31m\nc <img> @team"},
		}},
	}
}

func runReportCommand(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := runCLI(append([]string{"report"}, args...), t.TempDir(), &out, &errOut)
	return out.String(), errOut.String(), code
}

func TestReportTextShowsNegativeNetAndCaveat(t *testing.T) {
	writeReportLog(t, reportRecord())
	out, _, code := runReportCommand(t)
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	for _, want := range []string{"-2.0s", "Not measured", "spawned a process", "demo|app"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	for _, banned := range []string{"\x1b", "argv-marker", "/private/work"} {
		if strings.Contains(out, banned) {
			t.Errorf("%q leaked in\n%s", banned, out)
		}
	}
}

func TestReportMarkdownEscapesCells(t *testing.T) {
	writeReportLog(t, reportRecord())
	out, _, code := runReportCommand(t, "--markdown")
	if code != 0 || !strings.Contains(out, "| --- |") || !strings.Contains(out, `demo\|app`) {
		t.Fatalf("exit %d\n%s", code, out)
	}
	for _, banned := range []string{"\x1b", "<img>", " @team", "a|b", "/private/work", "argv-marker"} {
		if strings.Contains(out, banned) {
			t.Errorf("%q leaked in\n%s", banned, out)
		}
	}
}

func TestReportJSON(t *testing.T) {
	writeReportLog(t, reportRecord())
	out, _, code := runReportCommand(t, "--json")
	var got runlog.Summary
	if err := json.Unmarshal([]byte(out), &got); err != nil || code != 0 {
		t.Fatalf("exit %d: %v\n%s", code, err, out)
	}
	if got.SchemaVersion != runlog.SummaryVersion || got.Runs != 1 || got.Time.NetSavedS != -2 {
		t.Fatalf("%+v", got)
	}
	if strings.Contains(out, "/private/work") || strings.Contains(out, "argv-marker") {
		t.Fatalf("leak:\n%s", out)
	}
}

func TestReportEmptyAndFiltered(t *testing.T) {
	writeReportLog(t)
	if out, _, code := runReportCommand(t); code != 0 || !strings.Contains(out, "no logged runs") {
		t.Fatalf("exit %d %q", code, out)
	}
	writeReportLog(t, reportRecord())
	for _, args := range [][]string{{"--since", "1h"}, {"--repo", "elsewhere"}} {
		if out, _, _ := runReportCommand(t, args...); !strings.Contains(out, "no logged runs") {
			t.Fatalf("%v: %q", args, out)
		}
	}
}

func TestReportUncachedWithoutReasonsHasNoTable(t *testing.T) {
	record := reportRecord()
	record.Events = nil
	writeReportLog(t, record)
	out, _, code := runReportCommand(t, "--markdown")
	if code != 0 || !strings.Contains(out, "1 passing files not cached") || strings.Contains(out, "What you can do") {
		t.Fatalf("exit %d\n%s", code, out)
	}
}

func TestReportUsage(t *testing.T) {
	tests := []struct {
		args []string
		code int
	}{
		{[]string{"--help"}, 0},
		{[]string{"--json", "--markdown"}, exitCodeUsage},
		{[]string{"--since"}, exitCodeUsage},
		{[]string{"--since", "soon"}, exitCodeUsage},
		{[]string{"extra"}, exitCodeUsage},
	}
	for _, tt := range tests {
		out, errOut, code := runReportCommand(t, tt.args...)
		if code != tt.code || !strings.Contains(out+errOut, reportUsage) {
			t.Errorf("%v: exit %d %q", tt.args, code, out+errOut)
		}
	}
}
