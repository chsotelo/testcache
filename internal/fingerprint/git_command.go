package fingerprint

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
)

// gitCommand runs git in repoRoot without letting the repository start a program: its
// configuration can name one as fsmonitor, hook, content filter or transport. A submodule has
// a configuration of its own, so callers that would enter one must tell git not to.
func gitCommand(repoRoot string, overrides []string, args ...string) *exec.Cmd {
	return gitCommandContext(context.Background(), repoRoot, overrides, args...)
}

// WorkTreeGitCommand is gitCommand for callers outside this package, content filters off too.
// It is false when those cannot be turned off.
func WorkTreeGitCommand(ctx context.Context, dir string, args ...string) (*exec.Cmd, bool) {
	overrides, ok := filterOverrides(dir)
	if !ok {
		return nil, false
	}
	return gitCommandContext(ctx, dir, overrides, args...), true
}

func gitCommandContext(ctx context.Context, repoRoot string, overrides []string, args ...string) *exec.Cmd {
	full := []string{"-C", repoRoot, "--no-optional-locks", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=" + os.DevNull}
	full = append(append(full, overrides...), args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	// A partial clone would otherwise fetch a missing object through a configured transport.
	cmd.Env = append(os.Environ(), "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=")
	return cmd
}

// filterOverrides turns off every content filter git is configured with. It is false when
// they cannot be listed or one cannot be named on a command line, and git must not be asked
// about the work tree then. Results do not change: where a filter applies, blob hashes are
// not used (see conversionSettings).
func filterOverrides(repoRoot string) ([]string, bool) {
	out, err := gitCommand(repoRoot, nil, "config", "-z", "--name-only", "--get-regexp",
		`^filter\..*\.(clean|smudge|process|required)$`).Output()
	var exit *exec.ExitError
	// Exit status 1 means no such setting.
	if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) {
		return nil, false
	}
	var overrides []string
	seen := map[string]bool{}
	for key := range bytes.SplitSeq(out, []byte{0}) {
		dot := bytes.LastIndexByte(key, '.')
		if dot < 0 {
			continue
		}
		driver := string(key[:dot])
		if strings.ContainsAny(driver, "=\n") {
			return nil, false
		}
		if seen[driver] {
			continue
		}
		seen[driver] = true
		overrides = append(overrides, "-c", driver+".clean=", "-c", driver+".smudge=",
			"-c", driver+".process=", "-c", driver+".required=false")
	}
	return overrides, true
}
