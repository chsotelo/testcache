package runlog

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestLoggerRoutesEachLevel(t *testing.T) {
	cases := []struct {
		level   Level
		stored  bool
		printed string
		verbose bool
	}{
		{LevelDebug, false, "", false},
		{LevelDebug, false, "tc: [verbose] m\n", true},
		{LevelInfo, true, "", false},
		{LevelInfo, true, "tc: [verbose] m [run c]\n", true},
		{LevelNotice, true, "tc: m\n", false},
		{LevelWarn, true, "tc: warning: m\n", false},
		{LevelError, true, "tc: error: m\n", false},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("%s verbose=%v", tc.level, tc.verbose), func(t *testing.T) {
			trace := NewTrace(Record{})
			var out bytes.Buffer
			NewLogger(trace, &out, tc.verbose).With(ComponentRun).Log(tc.level, "c", "m")
			if got := len(trace.CopyRecord().Events) == 1; got != tc.stored {
				t.Fatalf("stored=%v, want %v", got, tc.stored)
			}
			if out.String() != tc.printed {
				t.Fatalf("printed %q, want %q", out.String(), tc.printed)
			}
		})
	}
}

func TestLoggerRendersErrorsAndAttributes(t *testing.T) {
	trace := NewTrace(Record{})
	var out bytes.Buffer
	log := NewLogger(trace, &out, false).With(ComponentPersist)
	err := fmt.Errorf("write stats: %w", errors.New("disk full"))
	log.Warn(EventCacheWriteFailed, "could not save the cache statistics", "path", "/x/stats.json", "error", err, "files", 3)

	if got, want := out.String(), "tc: warning: could not save the cache statistics: write stats: disk full\n"; got != want {
		t.Fatalf("stderr %q, want %q", got, want)
	}
	ev := trace.CopyRecord().Events[0]
	if ev.Level != LevelWarn || ev.Component != ComponentPersist || ev.Code != EventCacheWriteFailed || ev.Count != 1 || ev.Time == "" {
		t.Fatalf("unexpected event %+v", ev)
	}
	want := map[string]string{"path": "/x/stats.json", "error": "write stats: disk full", "files": "3"}
	for k, v := range want {
		if ev.Attrs[k] != v {
			t.Fatalf("attr %s = %q, want %q", k, ev.Attrs[k], v)
		}
	}
}

func TestLoggerKeepsMalformedPairs(t *testing.T) {
	trace := NewTrace(Record{})
	NewLogger(trace, nil, false).Notice("c", "m", 42, "dangling")
	attrs := trace.CopyRecord().Events[0].Attrs
	if attrs[badKey] == "" {
		t.Fatalf("a malformed pair must not be lost: %v", attrs)
	}
}

func TestTraceMergesRepeatsAndBoundsEvents(t *testing.T) {
	trace := NewTrace(Record{})
	log := NewLogger(trace, nil, false)
	for range 3 {
		log.Info(EventUncacheablePass, "passing file not cached", "file", "a.test.ts")
	}
	for i := range maxEvents + 5 {
		log.Info("c", fmt.Sprintf("distinct %d", i))
	}
	rec := trace.CopyRecord()
	if rec.Events[0].Count != 3 || rec.Events[0].Attrs["file"] != "a.test.ts" {
		t.Fatalf("repeats must merge into the first event: %+v", rec.Events[0])
	}
	if len(rec.Events) != maxEvents || rec.EventsDropped != 6 {
		t.Fatalf("got %d events, %d dropped; want %d and 6", len(rec.Events), rec.EventsDropped, maxEvents)
	}
}

func TestLoggerSilentRecordsWithoutPrinting(t *testing.T) {
	trace := NewTrace(Record{})
	var out bytes.Buffer
	NewLogger(trace, &out, true).Silent().Error(EventRunFailed, "m")
	if out.Len() != 0 || len(trace.CopyRecord().Events) != 1 {
		t.Fatalf("silent: printed %q, stored %d", out.String(), len(trace.CopyRecord().Events))
	}
}

func TestEmitNormalizesForeignEvents(t *testing.T) {
	trace := NewTrace(Record{})
	var out bytes.Buffer
	NewLogger(trace, &out, false).Emit(Event{
		Level: LevelWarn, Component: "JS Worker!", Code: "Coverage-Unavailable", Msg: strings.Repeat("x", 5000), Count: 4,
	})
	ev := trace.CopyRecord().Events[0]
	if ev.Component != "js_worker" || ev.Code != "coverage_unavailable" || len(ev.Msg) > maxTextBytes+3 || ev.Count != 4 {
		t.Fatalf("unexpected normalization: comp=%q code=%q len=%d count=%d", ev.Component, ev.Code, len(ev.Msg), ev.Count)
	}
	if !strings.Contains(out.String(), "(x4)") {
		t.Fatalf("a merged event shows its count: %q", out.String())
	}
}

func TestNilLoggerAndTraceAreSafe(t *testing.T) {
	var log *Logger
	log.With(ComponentGC).Silent().Warn("c", "m")
	NewLogger(nil, nil, true).Error("c", "m")
}
