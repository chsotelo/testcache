package vitest

import (
	"path/filepath"
	"strings"

	"github.com/chsotelo/testcache/internal/lock"
)

// smallRunFiles is the most files a run may execute and still take the extra slot.
const smallRunFiles = 5

// acquireRunSlot waits for one of the slots that limit concurrent Vitest runs of a checkout.
// A small run may also take one extra slot, so it does not wait behind a full suite. A run
// holds at most one slot and takes no other lock while it holds it.
func (e *runEnv) acquireRunSlot(parsed ParsedArgs, toRun []string, onWait func()) (*lock.Guard, error) {
	dir, prefix := e.store.LocksDir(), string(pkgVitest)+"-"+e.store.CheckoutID
	if !mayUseSmallRunSlot(e, parsed, toRun) {
		return lock.AcquireSlot(dir, prefix, e.cfg.MaxConcurrentRuns, onWait)
	}
	// The regular slot first; its name is the one AcquireSlot gives it.
	return lock.AcquireFirst([]string{
		filepath.Join(dir, prefix+"-0.lock"),
		filepath.Join(dir, prefix+"-small.lock"),
	}, onWait)
}

// mayUseSmallRunSlot is false when the user chose how many runs there may be, and when the
// run may type-check: Vitest has every tsc write the same build info file.
func mayUseSmallRunSlot(env *runEnv, parsed ParsedArgs, toRun []string) bool {
	if env.cfg.MaxConcurrentRunsSet || env.cfg.MaxConcurrentRuns != 1 || len(toRun) > smallRunFiles {
		return false
	}
	for _, flag := range parsed.ForwardFlags {
		if strings.HasPrefix(flag, "--typecheck") {
			return false
		}
	}
	// Without the scope there is no telling which files the config type-checks.
	if env.discovery == nil || env.discovery.scope == nil {
		return false
	}
	for _, project := range env.discovery.scope.Projects {
		base := filepath.ToSlash(joinRepoPath(env.proj.RepoRoot, project.dir()))
		for _, pattern := range project.Typecheck {
			if strings.HasPrefix(pattern, "!") {
				continue
			}
			re := compileGlob(base, pattern)
			for _, file := range toRun {
				if re.MatchString(filepath.ToSlash(file)) {
					return false
				}
			}
		}
	}
	return true
}
