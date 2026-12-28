package runlog

import (
	"math"
	"strconv"
	"testing"
	"time"
)

func logged(records ...Record) []LoggedRun {
	out := make([]LoggedRun, len(records))
	for i, r := range records {
		out[i] = LoggedRun{Record: r}
	}
	return out
}

func uncachedEvent(reason string, count int) Event {
	return Event{
		Code: EventUncacheablePass, Msg: "a passing file was not cached: " + reason,
		Attrs: map[string]string{"file": "a.test.ts", "reason": reason}, Count: count,
	}
}

func passthroughEvent(msg string) Event {
	return Event{Code: EventPassthrough, Msg: msg, Count: 1}
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestSummarizeTime(t *testing.T) {
	work := PhaseDurations{Discover: 100, Hashing: 200, Lookup: 300, Persist: 400, GC: 500, Run: 9000}
	queued := PhaseDurations{LockWait: 4000}
	tests := []struct {
		name                   string
		runs                   []LoggedRun
		gross, queue, own, net float64
	}{
		{"empty log", nil, 0, 0, 0, 0},
		{"run time is not a cost", logged(Record{SavedS: 10, PhasesMs: work}), 10, 0, 1.5, 8.5},
		{"queued with nothing saved is negative", logged(Record{PhasesMs: queued}), 0, 4, 0, -4},
		{"old line without fields", logged(Record{}, Record{SchemaVersion: 1, SavedS: 1}), 1, 0, 0, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Summarize(tt.runs, SummaryOptions{}).Time
			if !near(got.GrossSavedS, tt.gross) || !near(got.QueueWaitS, tt.queue) || !near(got.TCWorkS, tt.own) || !near(got.NetSavedS, tt.net) {
				t.Fatalf("got %+v", got)
			}
		})
	}
}

func TestSummarizeCacheAndModes(t *testing.T) {
	s := Summarize(logged(
		Record{Mode: ModeCache, TCVersion: "a", Files: FileCounts{Discovered: 4, Cached: 4}},
		Record{Mode: ModeCache, TCVersion: "b", Files: FileCounts{Discovered: 4, Cached: 2, Run: 2}},
		Record{Mode: ModeCache, TCVersion: "b"},
		Record{Mode: ModeVerify, TCVersion: "b", Files: FileCounts{Discovered: 9, Run: 9}},
	), SummaryOptions{})
	want := CacheSummary{Runs: 2, FullyCachedRuns: 1, FilesCached: 6, FilesRun: 2, HitRate: 0.75}
	if s.Cache != want {
		t.Fatalf("cache %+v", s.Cache)
	}
	if s.Runs != 4 || len(s.Modes) != 2 || s.Modes[0] != (Count{"cache", 3}) || s.Versions[0] != (Count{"b", 3}) {
		t.Fatalf("runs %d modes %v versions %v", s.Runs, s.Modes, s.Versions)
	}
}

func TestSummarizeFilters(t *testing.T) {
	at := func(day int) string { return FormatTime(time.Date(2026, 1, day, 12, 0, 0, 0, time.UTC)) }
	runs := logged(
		Record{Time: at(1), RepoRoot: "/w/a"},
		Record{Time: at(5), RepoRoot: "/w/a"},
		Record{Time: at(9), RepoRoot: "/w/b"},
		Record{RepoRoot: "/w/a"},
	)
	tests := []struct {
		name string
		opts SummaryOptions
		runs int
		from string
	}{
		{"everything", SummaryOptions{}, 4, at(1)},
		{"since", SummaryOptions{Since: time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)}, 2, at(5)},
		{"repo", SummaryOptions{RepoRoot: "/w/b"}, 1, at(9)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := Summarize(runs, tt.opts)
			if s.Runs != tt.runs || s.Period.From != tt.from {
				t.Fatalf("runs %d from %q", s.Runs, s.Period.From)
			}
		})
	}
}

func TestParseSince(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		in   string
		want time.Time
		ok   bool
	}{
		{"7d", now.AddDate(0, 0, -7), true},
		{"24h", now.Add(-24 * time.Hour), true},
		{"2026-01-31", time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC), true},
		{"", time.Time{}, false},
		{"0d", time.Time{}, false},
		{"-1d", time.Time{}, false},
		{"999999999d", time.Time{}, false},
		{"yesterday", time.Time{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := ParseSince(tt.in, now)
			if (err == nil) != tt.ok || !got.Equal(tt.want) {
				t.Fatalf("got %v, %v", got, err)
			}
		})
	}
}

func TestSummarizeUncachedReasons(t *testing.T) {
	s := Summarize(logged(
		Record{Files: FileCounts{Uncacheable: 3}, Events: []Event{
			uncachedEvent("network access: ::1:1; network access: 127.0.0.1:1", 2),
			uncachedEvent("the run reported 7 unhandled errors outside any test (TypeError: x)", 1),
		}},
		Record{Files: FileCounts{Uncacheable: 8}, Events: []Event{
			uncachedEvent("the run reported 13 unhandled errors outside any test (TypeError: y)", 4),
			uncachedEvent("the run reported an unhandled error outside any test", 1),
			uncachedEvent("network access: 10.0.0.1:2", 3),
			{Code: EventUncacheablePass, Msg: "a passing file was not cached: excluded by testcache.json"},
		}},
	), SummaryOptions{}).Uncached
	if s.Passes != 11 || len(s.Reasons) != 3 {
		t.Fatalf("%+v", s)
	}
	unhandled, network := s.Reasons[0], s.Reasons[1]
	if unhandled.Reason != "the run reported N unhandled errors outside any test" || unhandled.Files != 6 {
		t.Fatalf("unhandled %+v", unhandled)
	}
	if network.Reason != "network access" || network.Files != 5 || network.Hint == "" ||
		network.Example != "network access: ::1:1; network access: 127.0.0.1:1" {
		t.Fatalf("network %+v", network)
	}
	if s.Reasons[2].Files != 1 {
		t.Fatalf("event without count %+v", s.Reasons[2])
	}
}

func TestSummarizeUncachedMarginsShareARow(t *testing.T) {
	s := Summarize(logged(Record{Events: []Event{
		uncachedEvent("modified during the run or less than 150ms before it: a.ts", 1),
		uncachedEvent("modified during the run or less than 2s before it: b.ts", 1),
	}}), SummaryOptions{}).Uncached
	if len(s.Reasons) != 1 || s.Reasons[0].Files != 2 || s.Reasons[0].Hint == "" {
		t.Fatalf("%+v", s.Reasons)
	}
}

func TestSummarizePeriodOrdersByInstant(t *testing.T) {
	early, late := "2026-01-02T03:04:05Z", "2026-01-02T03:04:05.500Z"
	for _, runs := range [][]LoggedRun{logged(Record{Time: early}, Record{Time: late}), logged(Record{Time: late}, Record{Time: early})} {
		if got := Summarize(runs, SummaryOptions{}).Period; got != (Period{From: early, To: late}) {
			t.Fatalf("%+v", got)
		}
	}
}

func TestSummarizeExampleIsSanitized(t *testing.T) {
	tests := []struct{ reason, want string }{
		{"spawned a process: /opt/tools/bin/node", "spawned a process: .../node"},
		{"changed during the run: /home/u/repo/src/a.ts", "changed during the run: src/a.ts"},
		{"changed during the run: @/features/a.ts", "changed during the run: @/features/a.ts"},
		{"network access: http://user:pw@host/x?token=abc", "network access: http://***@host/x?token=***"},
		{"spawned a process: tool --api-key=abc Bearer xyz", "spawned a process: tool --api-key=*** Bearer ***"},
	}
	for _, tt := range tests {
		t.Run(tt.reason, func(t *testing.T) {
			rec := Record{RepoRoot: "/home/u/repo", Events: []Event{uncachedEvent(tt.reason, 1)}}
			got := Summarize(logged(rec), SummaryOptions{}).Uncached.Reasons[0].Example
			if got != tt.want {
				t.Fatalf("got %q", got)
			}
		})
	}
}

func TestSummarizePassthrough(t *testing.T) {
	s := Summarize(logged(
		Record{Mode: ModePassthrough, DurationMs: 2000, Events: []Event{passthroughEvent("running plain vitest: tc does not model -u")}},
		Record{Mode: ModePassthrough, DurationMs: 3000, Events: []Event{passthroughEvent("running plain vitest: tc does not model -u")}},
		Record{Mode: ModePassthrough, DurationMs: 500, Events: []Event{{Code: EventDiscoveryFailed, Msg: "vitest list failed; running plain vitest"}}},
		Record{Mode: ModePassthrough, DurationMs: 100},
		Record{Mode: ModeCache},
	), SummaryOptions{}).Passthrough
	if s.Runs != 4 || !near(s.DurationS, 5.6) || len(s.Reasons) != 3 {
		t.Fatalf("%+v", s)
	}
	if s.Reasons[0] != (PassthroughReason{Reason: "tc does not model -u", Runs: 2, DurationS: 5}) {
		t.Fatalf("%+v", s.Reasons[0])
	}
}

func TestSummarizeRepos(t *testing.T) {
	var records []Record
	add := func(root string, n int) {
		for range n {
			records = append(records, Record{Mode: ModeCache, RepoRoot: root, SavedS: 1, Files: FileCounts{Discovered: 2, Cached: 1, Run: 1}})
		}
	}
	add("/x/one/app", 3)
	add("/x/two/app", 2)
	for i := range 10 {
		add("/x/r"+strconv.Itoa(i), 1)
	}
	add("", 1)
	s := Summarize(logged(records...), SummaryOptions{})
	if len(s.Repos) != maxReportRepos || s.OtherRepos == nil {
		t.Fatalf("repos %d other %v", len(s.Repos), s.OtherRepos)
	}
	if s.Repos[0].Name != "one/app" || s.Repos[1].Name != "two/app" || s.Repos[0].Runs != 3 {
		t.Fatalf("%+v", s.Repos[:2])
	}
	if s.OtherRepos.Repos != 3 || s.OtherRepos.Runs != 3 || !near(s.OtherRepos.NetSavedS, 3) || !near(s.OtherRepos.HitRate, 0.5) {
		t.Fatalf("other %+v", s.OtherRepos)
	}
}

func TestSummarizeAnomaliesAndDropped(t *testing.T) {
	s := Summarize(logged(
		Record{Anomalies: []Anomaly{{Code: AnomalyStaleEntry}, {Code: AnomalySlowRun}}, EventsDropped: 5},
		Record{Anomalies: []Anomaly{{Code: AnomalySlowRun}}},
	), SummaryOptions{})
	if len(s.Anomalies) != 2 || s.Anomalies[0] != (Count{string(AnomalySlowRun), 2}) {
		t.Fatalf("%v", s.Anomalies)
	}
	if s.EventsDropped != (DroppedSummary{Runs: 1, Events: 5}) {
		t.Fatalf("%+v", s.EventsDropped)
	}
}
