package vitest

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
)

// noConfigFile stands in the key for a run Vitest does without any config file.
const noConfigFile = "none"

// launchInputs are how Vitest is started: which config, root and directory it gets. They are
// part of every key, like NODE_OPTIONS, which joins it with the environment.
func (e *runEnv) launchInputs() []string {
	cfg := noConfigFile
	if e.proj.BaseConfigFile != "" {
		cfg = relSlashPath(e.proj.RepoRoot, e.proj.BaseConfigFile)
	}
	inputs := []string{
		"tc:config=" + cfg,
		"tc:root=" + relSlashPath(e.proj.RepoRoot, e.proj.ProjectRoot),
		"tc:cwd=" + relSlashPath(e.proj.RepoRoot, e.proj.RunDir),
	}
	if e.launcher != "" {
		inputs = append(inputs, "tc:launcher="+e.launcher)
	}
	return inputs
}

// launcherIdentity hashes the program that starts Vitest when it is not a file of the vitest
// package, which the version already covers: a pnpm shell shim, or anything put in its place.
// The repository root is replaced, so that every checkout with the same shim shares hits.
// A symlink into the package (npm, yarn) gives "", which leaves the key as it was.
func launcherIdentity(proj ProjectInfo) string {
	target := resolveRealPath(proj.VitestBin)
	if proj.VitestPkgDir != "" && strings.HasPrefix(target, proj.VitestPkgDir+string(filepath.Separator)) {
		return ""
	}
	data, err := os.ReadFile(target)
	if err != nil {
		return "unreadable"
	}
	data = bytes.ReplaceAll(data, []byte(proj.RepoRoot), []byte(repoMarker))
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// keyArgs are the launch inputs and the Vitest flags that are part of a test file's key.
func (e *runEnv) keyArgs(parsed ParsedArgs) []string {
	return append(e.launchInputs(), parsed.CacheableFlags...)
}
