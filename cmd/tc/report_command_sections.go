package main

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/chsotelo/testcache/internal/runlog"
)

// reportSection is one block of the report, shared by the text and the markdown forms. The
// first row of table holds the headers.
type reportSection struct {
	title string
	lines []string
	table [][]string
}

const (
	maxReportReasons = 10
	noteNotMeasured  = "Not measured, so not subtracted: the cost of recording coverage while tests run."
	noteEstimate     = "Saved time is an estimate from the runs that stored the results; it can exceed what plain Vitest would take."
)

func buildReportSections(s runlog.Summary) []reportSection {
	sections := []reportSection{
		overviewSection(s), timeSection(s.Time), cacheSection(s.Cache),
		uncachedSection(s.Uncached), passthroughSection(s.Passthrough), repoSection(s),
	}
	if len(s.Anomalies) > 0 {
		sections = append(sections, anomalySection(s.Anomalies))
	}
	if d := s.EventsDropped; d.Runs > 0 {
		sections = append(sections, reportSection{title: "Note", lines: []string{fmt.Sprintf(
			"%d events of %d runs were not kept: reason counts are a lower bound.", d.Events, d.Runs)}})
	}
	return sections
}

func overviewSection(s runlog.Summary) reportSection {
	lines := []string{
		fmt.Sprintf("Period: %s to %s", orDash(s.Period.From), orDash(s.Period.To)),
		fmt.Sprintf("Runs: %d (%s)", s.Runs, joinCounts(s.Modes)),
	}
	if len(s.Versions) > 1 {
		lines = append(lines, "tc versions: "+joinCounts(s.Versions))
	}
	return reportSection{title: "tc report", lines: lines}
}

func timeSection(t runlog.TimeSummary) reportSection {
	return reportSection{
		title: "Time",
		lines: []string{noteNotMeasured, noteEstimate},
		table: [][]string{
			{"Measure", "Time"},
			{"Gross saved", formatSeconds(t.GrossSavedS)},
			{"Minus queue wait", formatSeconds(t.QueueWaitS)},
			{"Minus tc's own work", formatSeconds(t.TCWorkS)},
			{"Net saved", formatSeconds(t.NetSavedS)},
		},
	}
}

func cacheSection(c runlog.CacheSummary) reportSection {
	if c.Runs == 0 {
		return reportSection{title: "Cache", lines: []string{"No cache-mode run had test files."}}
	}
	return reportSection{title: "Cache", lines: []string{
		fmt.Sprintf("File hit rate: %s (%d cached, %d run)", formatPercent(c.HitRate), c.FilesCached, c.FilesRun),
		fmt.Sprintf("Runs fully served from the cache: %d of %d", c.FullyCachedRuns, c.Runs),
	}}
}

func uncachedSection(u runlog.UncachedSummary) reportSection {
	section := reportSection{title: "Why passing files were not cached"}
	if len(u.Reasons) == 0 && u.Passes == 0 {
		section.lines = []string{"No passing file was refused by the cache."}
		return section
	}
	section.lines = []string{fmt.Sprintf("%d passing files not cached (a file counts once per run).", u.Passes)}
	if rest := len(u.Reasons) - maxReportReasons; rest > 0 {
		section.lines = append(section.lines, fmt.Sprintf("%d more reasons: see --json.", rest))
	}
	if len(u.Reasons) == 0 {
		// The log drops events past its cap: the count survives, the reasons may not.
		return section
	}
	section.table = [][]string{{"Files", "Reason", "Example", "What you can do"}}
	for _, r := range u.Reasons[:min(len(u.Reasons), maxReportReasons)] {
		section.table = append(section.table, []string{strconv.Itoa(r.Files), r.Reason, r.Example, orDash(r.Hint)})
	}
	return section
}

func passthroughSection(p runlog.PassthroughSummary) reportSection {
	section := reportSection{title: "Runs handed to plain Vitest"}
	if p.Runs == 0 {
		section.lines = []string{"None."}
		return section
	}
	section.lines = []string{fmt.Sprintf("%d runs, %s in total.", p.Runs, formatSeconds(p.DurationS))}
	section.table = [][]string{{"Runs", "Time", "Reason"}}
	for _, r := range p.Reasons[:min(len(p.Reasons), maxReportReasons)] {
		section.table = append(section.table, []string{strconv.Itoa(r.Runs), formatSeconds(r.DurationS), r.Reason})
	}
	return section
}

func repoSection(s runlog.Summary) reportSection {
	table := [][]string{{"Repository", "Runs", "Hit rate", "Net saved"}}
	row := func(name string, runs int, hitRate, net float64) {
		table = append(table, []string{name, strconv.Itoa(runs), formatPercent(hitRate), formatSeconds(net)})
	}
	for _, r := range s.Repos {
		row(r.Name, r.Runs, r.HitRate, r.NetSavedS)
	}
	if o := s.OtherRepos; o != nil {
		row(fmt.Sprintf("(%d others)", o.Repos), o.Runs, o.HitRate, o.NetSavedS)
	}
	return reportSection{title: "Repositories", table: table}
}

func anomalySection(anomalies []runlog.Count) reportSection {
	table := [][]string{{"Anomaly", "Runs"}}
	for _, a := range anomalies {
		table = append(table, []string{a.Name, strconv.Itoa(a.Count)})
	}
	return reportSection{title: "Anomalies", table: table}
}

func joinCounts(counts []runlog.Count) string {
	parts := make([]string, len(counts))
	for i, c := range counts {
		parts[i] = fmt.Sprintf("%s %d", c.Name, c.Count)
	}
	return strings.Join(parts, ", ")
}

func formatPercent(ratio float64) string {
	return fmt.Sprintf("%.1f%%", ratio*100)
}

// formatSeconds keeps the sign: a negative net saving must read as a cost.
func formatSeconds(s float64) string {
	sign := ""
	if s < 0 {
		sign, s = "-", -s
	}
	switch {
	case s >= 3600:
		return fmt.Sprintf("%s%.1fh", sign, s/3600)
	case s >= 60:
		return fmt.Sprintf("%s%.1fm", sign, s/60)
	case s < 0.05:
		return "0.0s"
	}
	return fmt.Sprintf("%s%.1fs", sign, s)
}
