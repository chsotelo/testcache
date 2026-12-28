package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/chsotelo/testcache/internal/config"
	"github.com/chsotelo/testcache/internal/runlog"
	"github.com/chsotelo/testcache/internal/runner"
)

// runFinish is everything known when a logged run ends.
type runFinish struct {
	inv         runInvocation
	trace       *runlog.Trace
	log         *runlog.Logger
	started     time.Time
	outcome     runOutcome
	code        int
	interrupted bool
}

// finishRunLog completes the record, appends it to the run log and starts the alert command.
// Nothing here may change the outcome of the test run: failures are reported and dropped.
func finishRunLog(fin runFinish) {
	stderr := fin.inv.stderr
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(stderr, "tc: warning: run log failed: %v\n", r)
		}
	}()
	baseDir, err := config.CacheBaseDir()
	if err != nil {
		return
	}
	runLog := runlog.OpenLog(baseDir)
	if msg := runLog.TakeAlertFailure(); msg != "" {
		fin.log.With(runlog.ComponentRunLog).Warn(runlog.EventAlertFailed, "the alertCommand of an earlier run failed", runlog.AttrError, msg)
	}

	rec := completeRecord(fin)
	if history, err := runLog.ReadRepoHistory(rec.RepoID); err == nil {
		rec.Anomalies = append(rec.Anomalies, runlog.DetectAnomalies(rec, history)...)
	}
	line, err := runlog.EncodeLine(rec)
	if err == nil {
		err = runLog.AppendLine(line)
	}
	if err != nil {
		fmt.Fprintf(stderr, "tc: warning: %v\n", err)
		return
	}
	if runlog.ShouldAlert(rec) {
		startAlert(alertStart{line: line, log: runLog})
	}
}

// completeRecord adds what only the end of the run knows: duration, exit code, error.
func completeRecord(fin runFinish) runlog.Record {
	trace := fin.trace
	switch err := fin.outcome.err; {
	case fin.interrupted:
		trace.AddAnomaly(runlog.AnomalyInterrupted, "stopped by a signal")
	case err != nil && !runner.IsUsageError(err):
		trace.AddAnomaly(runlog.AnomalyInternalError, err.Error())
		// reportRunOutcome already printed the error.
		fin.log.Silent().Error(runlog.EventRunFailed, "tc failed", runlog.AttrError, err)
	}
	rec := trace.CopyRecord()
	ended := time.Now()
	rec.EndTime = runlog.FormatTime(ended)
	rec.DurationMs = ended.Sub(fin.started).Milliseconds()
	rec.TCExit = fin.code
	if fin.outcome.err != nil && !fin.interrupted {
		rec.Error = fin.outcome.err.Error()
	}
	return rec
}

// alertStart is what launching the alert command needs.
type alertStart struct {
	line []byte
	log  runlog.Log
}

// userAlertCommand is the alertCommand of the user config, the only one there is: loading no
// repository reads no repository file.
func userAlertCommand() (string, error) {
	cfg, _, err := config.Load("", "")
	return cfg.AlertCommand, err
}

// startAlert launches the configured alertCommand in a detached helper process and returns
// at once: the helper enforces the timeout and records a failure for the next run to print.
func startAlert(req alertStart) {
	if command, err := userAlertCommand(); err != nil || command == "" {
		return
	}
	if err := launchAlertHelper(req); err != nil {
		req.log.SaveAlertFailure(fmt.Errorf("alertCommand could not start: %w", err))
	}
}

// launchAlertHelper starts the detached helper with the log line on its standard input.
func launchAlertHelper(req alertStart) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	payload, err := req.log.OpenPayload(req.line)
	if err != nil {
		return err
	}
	defer func() { _ = payload.Close() }() // the helper holds its own descriptor
	helper := exec.Command(self, string(cmdAlertExec))
	helper.Stdin = payload
	helper.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := helper.Start(); err != nil {
		return err
	}
	return helper.Process.Release()
}

// maxAlertLineBytes bounds what the helper reads; a log line is at most 32 KiB.
const maxAlertLineBytes = 64 << 10

// runAlertExec is the detached helper behind startAlert: `tc alert-exec`, with the log line on
// stdin. It takes no command, so permission to run tc is not permission to run any shell
// command: it reads the user's alertCommand itself.
func runAlertExec(args []string) int {
	if len(args) != 0 {
		return exitCodeUsage
	}
	command, err := userAlertCommand()
	if err != nil {
		return exitCodeFailure
	}
	if command == "" {
		return 0
	}
	line, err := io.ReadAll(io.LimitReader(os.Stdin, maxAlertLineBytes))
	if err != nil {
		return exitCodeFailure
	}
	baseDir, err := config.CacheBaseDir()
	if err != nil {
		return exitCodeFailure
	}
	req := runlog.AlertRequest{Command: command, Line: line, Timeout: runlog.AlertTimeout}
	if err := runlog.OpenLog(baseDir).ExecuteAlert(req); err != nil {
		return exitCodeFailure
	}
	return 0
}
