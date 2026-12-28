package cache

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	gitEntryName     = ".git"
	gitdirPrefix     = "gitdir:"
	gitCommonDirFile = "commondir"
	gitWorktreesDir  = "worktrees"
	gitBackRefFile   = "gitdir"
	checkoutIDLength = 8
	// EnvRepoID names the repository explicitly, for checkouts whose path changes from one run
	// to the next, such as a pool of CI runners that each clone into their own directory.
	EnvRepoID       = "TESTCACHE_REPO_ID"
	envRepoIDPrefix = "env:"
)

// ResolveRepoIdentity returns what identifies a repository whichever checkout tc runs in: the
// git directory shared by the main checkout and every `git worktree` of it. Cache keys are
// built from repo-relative paths and content hashes, so checkouts of one repository can share
// results; only the place they are stored has to be the same. Outside git, when the git files
// cannot be read, or when a .git file names a git directory that does not name this checkout
// back, the checkout path itself is the identity: a crafted checkout must not get the cache of
// another repository.
func ResolveRepoIdentity(repoRoot string) string {
	if id := strings.TrimSpace(os.Getenv(EnvRepoID)); id != "" {
		return envRepoIDPrefix + id
	}
	dotGit := filepath.Join(repoRoot, gitEntryName)
	info, err := os.Lstat(dotGit)
	if err != nil {
		return repoRoot
	}
	if info.IsDir() {
		return resolveDir(dotGit, repoRoot)
	}
	// git never links a .git file, and a link to another checkout's would pass for it.
	if !info.Mode().IsRegular() {
		return repoRoot
	}
	data, err := os.ReadFile(dotGit)
	if err != nil {
		return repoRoot
	}
	gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(data)), gitdirPrefix)
	if !ok {
		return repoRoot
	}
	gitdir = absFrom(repoRoot, strings.TrimSpace(gitdir))
	gitdir = resolveDir(gitdir, repoRoot)
	common, err := os.ReadFile(filepath.Join(gitdir, gitCommonDirFile))
	if errors.Is(err, fs.ErrNotExist) {
		// A submodule: its git directory is its own repository.
		if namesWorkTree(gitdir, repoRoot) {
			return gitdir
		}
		return repoRoot
	}
	if err != nil {
		return repoRoot
	}
	commonDir := resolveDir(absFrom(gitdir, strings.TrimSpace(string(common))), repoRoot)
	if !isLinkedWorktree(gitdir, commonDir, dotGit) {
		return repoRoot
	}
	return commonDir
}

// isLinkedWorktree reports whether gitdir is one of commonDir's worktrees and names dotGit as
// its .git file. Living under commonDir, it was not brought along by the checkout.
func isLinkedWorktree(gitdir, commonDir, dotGit string) bool {
	if !sameFile(filepath.Dir(gitdir), filepath.Join(commonDir, gitWorktreesDir)) {
		return false
	}
	back, err := os.ReadFile(filepath.Join(gitdir, gitBackRefFile))
	return err == nil && sameFile(absFrom(gitdir, strings.TrimSpace(string(back))), dotGit)
}

// namesWorkTree reports whether the core.worktree of gitdir points at repoRoot. git reads the
// file, for its quoting rules; reading a named file runs nothing.
func namesWorkTree(gitdir, repoRoot string) bool {
	// Sparse checkouts move the setting to config.worktree.
	for _, name := range []string{"config", "config.worktree"} {
		out, err := exec.Command("git", "config", "--file", filepath.Join(gitdir, name), "--get", "core.worktree").Output()
		if err == nil && sameFile(absFrom(gitdir, strings.TrimSuffix(string(out), "\n")), repoRoot) {
			return true
		}
	}
	return false
}

func sameFile(a, b string) bool {
	first, err := os.Stat(a)
	if err != nil {
		return false
	}
	second, err := os.Stat(b)
	return err == nil && os.SameFile(first, second)
}

func absFrom(base, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(base, path)
}

func resolveDir(dir, fallback string) string {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return fallback
	}
	return real
}

// ComputeCheckoutID identifies one checkout (the main one or a worktree) inside a repository,
// for the few things that must not be shared, such as the limit on concurrent Vitest runs.
func ComputeCheckoutID(absRepoRoot string) string {
	sum := sha256.Sum256([]byte(absRepoRoot))
	return hex.EncodeToString(sum[:])[:checkoutIDLength]
}
