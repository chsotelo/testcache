package cache

import (
	"os"
	"path/filepath"
	"testing"
)

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestResolveRepoIdentity(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	main := filepath.Join(root, "main")
	gitDir := filepath.Join(main, ".git")
	worktreeGit := filepath.Join(gitDir, "worktrees", "feature")
	mustWrite(t, filepath.Join(worktreeGit, "commondir"), "../..\n")
	linked := filepath.Join(root, "linked")
	mustWrite(t, filepath.Join(worktreeGit, "gitdir"), filepath.Join(linked, ".git")+"\n")
	mustWrite(t, filepath.Join(linked, ".git"), "gitdir: "+worktreeGit+"\n")
	submodule := filepath.Join(main, "sub")
	mustWrite(t, filepath.Join(gitDir, "modules", "sub", "HEAD"), "ref: refs/heads/main\n")
	mustWrite(t, filepath.Join(gitDir, "modules", "sub", "config"), "[core]\n\tworktree = ../../../sub\n")
	mustWrite(t, filepath.Join(submodule, ".git"), "gitdir: ../.git/modules/sub\n")
	plain := filepath.Join(root, "plain")
	mustWrite(t, filepath.Join(plain, "package.json"), "{}")
	broken := filepath.Join(root, "broken")
	mustWrite(t, filepath.Join(broken, ".git"), "not a git file\n")

	cases := map[string]struct{ repoRoot, want string }{
		"main checkout":    {main, gitDir},
		"linked worktree":  {linked, gitDir},
		"submodule":        {submodule, filepath.Join(gitDir, "modules", "sub")},
		"not a repository": {plain, plain},
		"unreadable .git":  {broken, broken},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := ResolveRepoIdentity(tc.repoRoot); got != tc.want {
				t.Fatalf("want %s, got %s", tc.want, got)
			}
		})
	}
	if NewStore(root, main).RepoID != NewStore(root, linked).RepoID {
		t.Fatal("a worktree must use the cache directory of its repository")
	}
	if NewStore(root, main).CheckoutID == NewStore(root, linked).CheckoutID {
		t.Fatal("each checkout needs its own id for what is not shared")
	}
}

func TestDepVariantsAreKeptNewestFirstAndBounded(t *testing.T) {
	store := NewStore(t.TempDir(), t.TempDir())
	const baseKey = "base"
	save := func(dep string) {
		t.Helper()
		if err := store.SaveDeps(DepRecord{BaseKey: baseKey, TestFile: "a.test.ts", Deps: []string{dep}}); err != nil {
			t.Fatal(err)
		}
	}
	save("one")
	save("two")
	save("one")
	rec, err := store.LoadDeps(baseKey)
	if err != nil || rec == nil {
		t.Fatalf("load: %v %v", rec, err)
	}
	variants := rec.Variants()
	if len(variants) != 2 || variants[0].Deps[0] != "one" || variants[1].Deps[0] != "two" {
		t.Fatalf("want [one two] without duplicates, got %+v", variants)
	}
	for i := range maxOlderDepVariants + 5 {
		save(string(rune('a' + i)))
	}
	rec, _ = store.LoadDeps(baseKey)
	if got := len(rec.Variants()); got != maxOlderDepVariants+1 {
		t.Fatalf("want %d variants at most, got %d", maxOlderDepVariants+1, got)
	}
}

// A pool of CI runners clones into a different directory each time: TESTCACHE_REPO_ID names
// the repository so that every clone uses the same cache directory.
func TestRepoIdentityFromEnv(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	first := filepath.Join(root, "runner-1", "repo")
	second := filepath.Join(root, "runner-2", "repo")
	mustWrite(t, filepath.Join(first, ".git", "HEAD"), "ref: refs/heads/main\n")
	mustWrite(t, filepath.Join(second, ".git", "HEAD"), "ref: refs/heads/main\n")
	if NewStore(root, first).RepoID == NewStore(root, second).RepoID {
		t.Fatal("without TESTCACHE_REPO_ID two clones are two repositories")
	}
	t.Setenv(EnvRepoID, "org/repo")
	if NewStore(root, first).RepoID != NewStore(root, second).RepoID {
		t.Fatal("TESTCACHE_REPO_ID must give every clone the same cache directory")
	}
	if NewStore(root, first).CheckoutID == NewStore(root, second).CheckoutID {
		t.Fatal("each checkout keeps its own id for what is not shared")
	}
}
