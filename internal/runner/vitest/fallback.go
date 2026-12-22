package vitest

import (
	"context"
	"errors"

	"github.com/chsotelo/testcache/internal/runlog"
	"github.com/chsotelo/testcache/internal/runner"
)

// notStartedError is a failure of tc's own work before Vitest started.
type notStartedError struct{ cause error }

func (e notStartedError) Error() string { return e.cause.Error() }

func (e notStartedError) Unwrap() error { return e.cause }

func notStarted(err error) error { return notStartedError{cause: err} }

func isNotStarted(err error) bool {
	var target notStartedError
	return errors.As(err, &target)
}

// uncachedReason is why this project and these options are left to Vitest.
func uncachedReason(env *runEnv, parsed ParsedArgs) string {
	switch {
	case !parsed.supports(env.proj.VitestVersion):
		return "an option this vitest version does not have"
	case env.proj.ConfigMissing:
		return "--config names no file under the root"
	case parsed.FullReport && !env.cfg.PartialReports:
		return "a report file or machine-readable reporter must list every test (testcache.json partialReports)"
	}
	return ""
}

func (r *Runner) handToVitest(ctx context.Context, workDir string, opts runner.RunOptions, reason string) (int, error) {
	opts.Log.Info(runlog.EventPassthrough, "running plain vitest: "+reason)
	return r.runPassthrough(ctx, workDir, opts)
}

// afterFailure keeps a failure of tc from breaking the test run: unless the run was
// interrupted or plain Vitest would fail the same way, it warns once and runs plain Vitest.
func (r *Runner) afterFailure(ctx context.Context, workDir string, opts runner.RunOptions, err error) (int, error) {
	if runner.IsUsageError(err) || ctx.Err() != nil {
		return 1, err
	}
	opts.Log.Warn(runlog.EventPassthrough, "tc cannot cache this run; running plain vitest", runlog.AttrError, err)
	opts.Trace.AddAnomaly(runlog.AnomalyInternalError, err.Error())
	return r.runPassthrough(ctx, workDir, opts)
}
