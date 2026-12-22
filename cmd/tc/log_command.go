package main

import (
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/chsotelo/testcache/internal/config"
	"github.com/chsotelo/testcache/internal/runlog"
)

const (
	flagAnomalies  cliFlag = "--anomalies"
	flagErrors     cliFlag = "--errors"
	flagRepo       cliFlag = "--repo"
	flagJSON       cliFlag = "--json"
	flagCount      cliFlag = "-n"
	flagRun        cliFlag = "--run"
	defaultLogRuns         = 20
	shortRunIDLen          = 8
	logUsage               = "Usage: tc log [-n <runs>] [--anomalies] [--errors] [--repo <path>] [--json] [--run <id>]"
)

// logQuery is the parsed `tc log` command line.
type logQuery struct {
	limit         int
	onlyAnomalies bool
	onlyErrors    bool
	repoPath      string
	rawJSON       bool
	showHelp      bool
	// runID, when set, selects the runs whose id starts with it and shows each in full.
	runID string
}

func parseLogArgs(args []string) (logQuery, error) {
	q := logQuery{limit: defaultLogRuns}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case isHelpFlag(arg):
			q.showHelp = true
		case arg == string(flagAnomalies):
			q.onlyAnomalies = true
		case arg == string(flagErrors):
			q.onlyErrors = true
		case arg == string(flagJSON):
			q.rawJSON = true
		case arg == string(flagRepo) || arg == string(flagCount) || arg == string(flagRun):
			if i+1 >= len(args) {
				return q, fmt.Errorf("%s requires a value", arg)
			}
			i++
			if err := q.applyValueFlag(arg, args[i]); err != nil {
				return q, err
			}
		default:
			return q, fmt.Errorf("unexpected argument %q", arg)
		}
	}
	return q, nil
}

func (q *logQuery) applyValueFlag(flag, value string) error {
	switch flag {
	case string(flagRepo):
		q.repoPath = value
		return nil
	case string(flagRun):
		q.runID = value
		return nil
	}
	n, err := strconv.Atoi(value)
	if err != nil || n < 1 {
		return fmt.Errorf("%s needs a positive number, got %q", flag, value)
	}
	q.limit = n
	return nil
}

func runLog(args []string, workDir string, stdout, stderr io.Writer) int {
	q, err := parseLogArgs(args)
	if err != nil {
		fmt.Fprintf(stderr, "tc log: %v\n%s\n", err, logUsage)
		return exitCodeUsage
	}
	if q.showHelp {
		fmt.Fprintln(stdout, logUsage)
		return 0
	}
	baseDir, err := config.CacheBaseDir()
	if err != nil {
		fmt.Fprintf(stderr, "tc log: %v\n", err)
		return exitCodeFailure
	}
	runs, err := runlog.OpenLog(baseDir).ReadAll()
	if err != nil {
		fmt.Fprintf(stderr, "tc log: %v\n", err)
		return exitCodeFailure
	}
	repoRoot := ""
	if q.repoPath != "" {
		repoRoot = resolveRepoRoot(filepath.Join(workDir, q.repoPath))
		if filepath.IsAbs(q.repoPath) {
			repoRoot = resolveRepoRoot(q.repoPath)
		}
	}
	selected := selectLoggedRuns(runs, q, repoRoot)
	if q.rawJSON {
		for _, r := range selected {
			fmt.Fprintf(stdout, "%s\n", r.Raw)
		}
		return 0
	}
	if q.runID != "" {
		if len(selected) == 0 {
			fmt.Fprintf(stderr, "tc log: no logged run has an id starting with %q\n", q.runID)
			return exitCodeFailure
		}
		for _, r := range selected {
			printRunDetail(stdout, r.Record)
		}
		return 0
	}
	printRunTable(stdout, selected)
	return 0
}

// selectLoggedRuns keeps the runs the query asks for and returns the last q.limit of them.
func selectLoggedRuns(runs []runlog.LoggedRun, q logQuery, repoRoot string) []runlog.LoggedRun {
	var out []runlog.LoggedRun
	for _, r := range runs {
		if q.onlyAnomalies && len(r.Record.Anomalies) == 0 {
			continue
		}
		if q.onlyErrors && !r.Record.Failed() {
			continue
		}
		if repoRoot != "" && r.Record.RepoRoot != repoRoot {
			continue
		}
		if q.runID != "" && !strings.HasPrefix(r.Record.RunID, q.runID) {
			continue
		}
		out = append(out, r)
	}
	if len(out) > q.limit {
		out = out[len(out)-q.limit:]
	}
	return out
}

func printRunTable(w io.Writer, runs []runlog.LoggedRun) {
	if len(runs) == 0 {
		fmt.Fprintln(w, "tc: no logged runs")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tTIME (UTC)\tREPO\tVIA\tMODE\tCACHED/RUN/ALL\tDURATION\tEXIT\tSAVED\tANOMALIES")
	for _, r := range runs {
		rec := r.Record
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%d/%d/%d\t%s\t%d\t%.1fs\t%s\n",
			shortRunID(rec.RunID), rec.Time, filepath.Base(rec.RepoRoot), rec.InvokedBy, rec.Mode,
			rec.Files.Cached, rec.Files.Run, rec.Files.Discovered,
			formatLogDuration(rec.DurationMs), rec.TCExit, rec.SavedS, joinAnomalyCodes(rec.Anomalies))
	}
	_ = tw.Flush()
}

// shortRunID is the part of a run id the table shows; "-" for lines older than run ids.
func shortRunID(id string) string {
	if id == "" {
		return "-"
	}
	return id[:min(len(id), shortRunIDLen)]
}

// printRunDetail shows one run in full: what ran, where, and every event it logged.
func printRunDetail(w io.Writer, rec runlog.Record) {
	exit := "-"
	if rec.VitestExit != nil {
		exit = strconv.Itoa(*rec.VitestExit)
	}
	fmt.Fprintf(w, "run %s  (schema %d, tc %s)\n", rec.RunID, rec.SchemaVersion, rec.TCVersion)
	fmt.Fprintf(w, "  time       %s -> %s (%s)\n", rec.Time, rec.EndTime, formatLogDuration(rec.DurationMs))
	fmt.Fprintf(w, "  repo       %s\n", rec.RepoRoot)
	fmt.Fprintf(w, "  cwd        %s\n", rec.Cwd)
	fmt.Fprintf(w, "  command    %s\n", strings.Join(rec.Argv, " "))
	fmt.Fprintf(w, "  mode       %s via %s\n", rec.Mode, rec.InvokedBy)
	fmt.Fprintf(w, "  exit       tc %d, vitest %s\n", rec.TCExit, exit)
	fmt.Fprintf(w, "  files      %d discovered, %d cached, %d run, %d uncacheable, %d quarantined\n",
		rec.Files.Discovered, rec.Files.Cached, rec.Files.Run, rec.Files.Uncacheable, rec.Files.Quarantined)
	p := rec.PhasesMs
	fmt.Fprintf(w, "  phases ms  discover %d, hashing %d, lookup %d, lock_wait %d, run %d, persist %d, gc %d\n",
		p.Discover, p.Hashing, p.Lookup, p.LockWait, p.Run, p.Persist, p.GC)
	e := rec.Env
	fmt.Fprintf(w, "  env        %s/%s ci=%v node=%s vitest=%s pm=%s config=%s\n",
		e.OS, e.Arch, e.CI, orDash(e.Node), orDash(e.Vitest), orDash(e.PackageManager), orDash(e.ConfigFile))
	if rec.Error != "" {
		fmt.Fprintf(w, "  error      %s\n", rec.Error)
	}
	for _, a := range rec.Anomalies {
		fmt.Fprintf(w, "  anomaly    %s: %s\n", a.Code, a.Detail)
	}
	for _, ev := range rec.Events {
		count := ""
		if ev.Count > 1 {
			count = fmt.Sprintf(" (x%d)", ev.Count)
		}
		fmt.Fprintf(w, "  %-6s     %s %s %s: %s%s%s\n", ev.Level, ev.Time, ev.Component, ev.Code, ev.Msg, count, formatEventAttrs(ev.Attrs))
	}
	if rec.EventsDropped > 0 {
		fmt.Fprintf(w, "  (%d more events not kept)\n", rec.EventsDropped)
	}
}

func formatEventAttrs(attrs map[string]string) string {
	if len(attrs) == 0 {
		return ""
	}
	keys := make([]string, 0, len(attrs))
	for k := range attrs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&b, " %s=%q", k, attrs[k])
	}
	return b.String()
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func formatLogDuration(ms int64) string {
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	return fmt.Sprintf("%.1fs", float64(ms)/1000)
}

func joinAnomalyCodes(anomalies []runlog.Anomaly) string {
	if len(anomalies) == 0 {
		return "-"
	}
	codes := make([]string, len(anomalies))
	for i, a := range anomalies {
		codes[i] = string(a.Code)
	}
	return strings.Join(codes, ",")
}
