package vitest

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/chsotelo/testcache/internal/cache"
	"github.com/chsotelo/testcache/internal/fingerprint"
)

// The tree may differ once Vitest has run: a new hasher forgets where symlinks led.
func TestRealPathsFollowTheHasher(t *testing.T) {
	root := resolveRealPath(t.TempDir())
	link := filepath.Join(root, "link")
	for _, name := range []string{"one", "two"} {
		writeFixtureFile(t, filepath.Join(root, name), name)
	}
	if err := os.Symlink("one", link); err != nil {
		t.Fatal(err)
	}
	env := &runEnv{
		proj:   ProjectInfo{RepoRoot: root},
		store:  cache.NewStore(t.TempDir(), root),
		hasher: fingerprint.NewHasher(root, fingerprint.LoadGitState(root), nil),
	}
	if got := env.realPaths().resolve(link); got != filepath.Join(root, "one") {
		t.Fatalf("resolved %s", got)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("two", link); err != nil {
		t.Fatal(err)
	}
	after := *env
	after.hasher = env.hasher.WithGitState(fingerprint.LoadGitState(root))
	if got := after.realPaths().resolve(link); got != filepath.Join(root, "two") {
		t.Fatalf("stale symlink resolution after the run: %s", got)
	}
}
