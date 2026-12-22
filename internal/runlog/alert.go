package runlog

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const (
	// AlertTimeout is how long an alertCommand may run before it is killed.
	AlertTimeout = 10 * time.Second
	// alertErrorFile holds the last alertCommand failure until the next run reports it.
	alertErrorFile = "alert-error.log"
	alertShell     = "/bin/sh"
	alertKillGrace = time.Second
)

// AlertRequest describes one alertCommand execution.
type AlertRequest struct {
	Command string
	Line    []byte
	Timeout time.Duration
}

// ExecuteAlert runs the alert command through /bin/sh -c with the log line on stdin and
// waits for it, killing its whole process group at the timeout. tc runs it in a detached
// helper process, so nothing here can delay or fail a test run. A failure is written to the
// alert error file for the next run to report.
func (l Log) ExecuteAlert(req AlertRequest) error {
	ctx, cancel := context.WithTimeout(context.Background(), req.Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, alertShell, "-c", req.Command)
	cmd.Stdin = bytes.NewReader(req.Line)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = alertKillGrace
	err := cmd.Run()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		err = fmt.Errorf("timed out after %s", req.Timeout)
	}
	err = fmt.Errorf("alertCommand failed: %w", err)
	l.SaveAlertFailure(err)
	return err
}

// OpenPayload returns a file holding line, already unlinked, to be the standard input of the
// detached alert helper: a command line has a size limit and shows in the process list.
func (l Log) OpenPayload(line []byte) (*os.File, error) {
	if err := l.ensurePrivateDir(); err != nil {
		return nil, fmt.Errorf("create run log dir: %w", err)
	}
	f, err := os.CreateTemp(l.Dir, "alert-*.tmp")
	if err != nil {
		return nil, fmt.Errorf("create alert payload: %w", err)
	}
	_ = os.Remove(f.Name())
	if _, err := f.Write(line); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("write alert payload: %w", err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("rewind alert payload: %w", err)
	}
	return f, nil
}

// SaveAlertFailure remembers an alert failure for the next run to report.
func (l Log) SaveAlertFailure(failure error) {
	_ = l.ensurePrivateDir()
	p := filepath.Join(l.Dir, alertErrorFile)
	_ = os.WriteFile(p, []byte(failure.Error()+"\n"), privateFileMode)
	tightenMode(p, privateFileMode)
}

// TakeAlertFailure returns the failure of an earlier alertCommand, once, or "".
func (l Log) TakeAlertFailure() string {
	p := filepath.Join(l.Dir, alertErrorFile)
	data, err := os.ReadFile(p)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			_ = os.Remove(p)
		}
		return ""
	}
	_ = os.Remove(p)
	return strings.TrimSpace(string(data))
}
