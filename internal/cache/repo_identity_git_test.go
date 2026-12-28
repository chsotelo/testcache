package cache

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func identityGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=tc", "-c", "user.email=tc@example.invalid",
		"-c", "commit.gpgsign=false", "-c", "protocol.file.allow=always"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// identityRepos makes a repository with a linked worktree and a submodule, all by git.
func identityRepos(t *testing.T) (root, main string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	main, lib := filepath.Join(root, "main"), filepath.Join(root, "lib")
	for _, dir := range []string{lib, main} {
		mustWrite(t, filepath.Join(dir, "a.txt"), "a\n")
		identityGit(t, dir, "init", "-q")
		identityGit(t, dir, "add", "-A")
		identityGit(t, dir, "commit", "-q", "-m", "init")
	}
	identityGit(t, main, "submodule", "add", "-q", lib, "sub")
	identityGit(t, main, "worktree", "add", "-q", filepath.Join(root, "linked"))
	return root, main
}

func assertIdentity(t *testing.T, checkout, want string) {
	t.Helper()
	if got := ResolveRepoIdentity(checkout); got != want {
		t.Fatalf("identity of %s = %s, want %s", checkout, got, want)
	}
}

func TestRealWorktreesAndSubmodulesKeepTheirIdentity(t *testing.T) {
	root, main := identityRepos(t)
	gitDir := filepath.Join(main, ".git")
	assertIdentity(t, main, gitDir)
	assertIdentity(t, filepath.Join(root, "linked"), gitDir)
	assertIdentity(t, filepath.Join(main, "sub"), filepath.Join(gitDir, "modules", "sub"))

	// A submodule's own worktree shares the submodule's identity.
	identityGit(t, filepath.Join(main, "sub"), "worktree", "add", "-q", filepath.Join(root, "sub-linked"))
	assertIdentity(t, filepath.Join(root, "sub-linked"), filepath.Join(gitDir, "modules", "sub"))

	// Newer git can write the links as relative paths.
	cmd := exec.Command("git", "-C", main, "-c", "worktree.useRelativePaths=true", "worktree", "add", "-q", filepath.Join(root, "relative"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("worktree add: %v\n%s", err, out)
	}
	assertIdentity(t, filepath.Join(root, "relative"), gitDir)
}

// A crafted checkout must not get the cache of a repository that does not know it.
func TestForgedGitFilesGetTheirOwnIdentity(t *testing.T) {
	root, main := identityRepos(t)
	gitDir := filepath.Join(main, ".git")
	cases := map[string]func(dir string){
		"another main git dir": func(dir string) { mustWrite(t, filepath.Join(dir, ".git"), "gitdir: "+gitDir+"\n") },
		"another worktree's git dir": func(dir string) {
			mustWrite(t, filepath.Join(dir, ".git"), "gitdir: "+filepath.Join(gitDir, "worktrees", "linked")+"\n")
		},
		"another submodule's git dir": func(dir string) {
			mustWrite(t, filepath.Join(dir, ".git"), "gitdir: "+filepath.Join(gitDir, "modules", "sub")+"\n")
		},
		"own git dir with a foreign commondir": func(dir string) {
			fake := filepath.Join(dir, "fake")
			mustWrite(t, filepath.Join(dir, ".git"), "gitdir: fake\n")
			mustWrite(t, filepath.Join(fake, "commondir"), gitDir+"\n")
			mustWrite(t, filepath.Join(fake, "gitdir"), filepath.Join(dir, ".git")+"\n")
		},
		"a link to a real worktree's .git file": func(dir string) {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(root, "linked", ".git"), filepath.Join(dir, ".git")); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, forge := range cases {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "crafted")
			dir, err := filepath.Abs(dir)
			if err != nil {
				t.Fatal(err)
			}
			forge(dir)
			assertIdentity(t, dir, dir)
		})
	}
}
