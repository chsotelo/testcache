package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/chsotelo/testcache/internal/config"
	"github.com/chsotelo/testcache/internal/runlog"
)

const (
	flagSince    cliFlag = "--since"
	flagMarkdown cliFlag = "--markdown"
	reportUsage          = "Usage: tc report [--since <7d|24h|2026-01-31>] [--repo <path>] [--json | --markdown]"
)

// reportQuery is the parsed `tc report` command line.
type reportQuery struct {
	since    time.Time
	repoPath string
	asJSON   bool
	markdown bool
	showHelp bool
}

func parseReportArgs(args []string, now time.Time) (reportQuery, error) {
	var q reportQuery
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case isHelpFlag(arg):
			q.showHelp = true
		case arg == string(flagJSON):
			q.asJSON = true
		case arg == string(flagMarkdown):
			q.markdown = true
		case arg == string(flagSince) || arg == string(flagRepo):
			if i+1 >= len(args) {
				return q, fmt.Errorf("%s requires a value", arg)
			}
			i++
			if err := q.applyValueFlag(arg, args[i], now); err != nil {
				return q, err
			}
		default:
			return q, fmt.Errorf("unexpected argument %q", arg)
		}
	}
	if q.asJSON && q.markdown {
		return q, errors.New("--json and --markdown exclude each other")
	}
	return q, nil
}

func (q *reportQuery) applyValueFlag(flag, value string, now time.Time) error {
	if flag == string(flagRepo) {
		q.repoPath = value
		return nil
	}
	since, err := runlog.ParseSince(value, now)
	q.since = since
	return err
}

func runReport(args []string, workDir string, stdout, stderr io.Writer) int {
	q, err := parseReportArgs(args, time.Now())
	if err != nil {
		fmt.Fprintf(stderr, "tc report: %v\n%s\n", err, reportUsage)
		return exitCodeUsage
	}
	if q.showHelp {
		fmt.Fprintln(stdout, reportUsage)
		return 0
	}
	if err := writeReport(stdout, q, workDir); err != nil {
		fmt.Fprintf(stderr, "tc report: %v\n", err)
		return exitCodeFailure
	}
	return 0
}

func writeReport(w io.Writer, q reportQuery, workDir string) error {
	baseDir, err := config.CacheBaseDir()
	if err != nil {
		return err
	}
	runs, err := runlog.OpenLog(baseDir).ReadAll()
	if err != nil {
		return err
	}
	opts := runlog.SummaryOptions{Since: q.since}
	if q.repoPath != "" {
		path := q.repoPath
		if !filepath.IsAbs(path) {
			path = filepath.Join(workDir, path)
		}
		opts.RepoRoot = resolveRepoRoot(path)
	}
	summary := runlog.Summarize(runs, opts)
	switch {
	case q.asJSON:
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(summary)
	case summary.Runs == 0:
		_, err = fmt.Fprintln(w, "tc: no logged runs")
		return err
	case q.markdown:
		return writeMarkdownReport(w, buildReportSections(summary))
	}
	return writeTextReport(w, buildReportSections(summary))
}
