package fingerprint

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/chsotelo/testcache/internal/cache"
)

// gitRepo is a real repository with a hasher whose file and blob cache outlives each load of
// the git state, as filehashes.json does across runs and checkouts.
type gitRepo struct {
	t     *testing.T
	dir   string
	files *cache.FileHashCache
}

func newGitRepo(t *testing.T) *gitRepo {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not found")
	}
	// The developer's own configuration must not decide the outcome.
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	files, err := cache.LoadFileHashCache(filepath.Join(t.TempDir(), "filehashes.json"))
	if err != nil {
		t.Fatal(err)
	}
	r := &gitRepo{t: t, dir: FindRepoRoot(t.TempDir()), files: files}
	r.git("init", "-q")
	r.git("config", "user.email", "t@example.invalid")
	r.git("config", "user.name", "t")
	return r
}

func (r *gitRepo) git(args ...string) {
	r.t.Helper()
	out, err := exec.Command("git", append([]string{"-C", r.dir}, args...)...).CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v %s", args, err, out)
	}
}

func (r *gitRepo) write(rel, content string) {
	r.t.Helper()
	path := filepath.Join(r.dir, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		r.t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		r.t.Fatal(err)
	}
}

func (r *gitRepo) commit() {
	r.t.Helper()
	r.git("add", "-A")
	r.git("commit", "-qm", "c")
}

// hash loads the git state afresh and hashes rel, as a new run does.
func (r *gitRepo) hash(rel string) string {
	r.t.Helper()
	state := LoadGitState(r.dir)
	if state == nil {
		r.t.Fatal("no git state")
	}
	// The files of a test are seconds old; a real run meets older ones.
	state.LoadedAt = time.Now().Add(time.Minute)
	got, err := NewHasher(r.dir, state, r.files).HashFile(filepath.Join(r.dir, rel))
	if err != nil {
		r.t.Fatal(err)
	}
	return got
}

func (r *gitRepo) fresh(rel string) string {
	r.t.Helper()
	got, err := NewHasher(r.dir, nil, nil).HashFile(filepath.Join(r.dir, rel))
	if err != nil {
		r.t.Fatal(err)
	}
	return got
}

// check requires that what the hasher says of rel is what the file holds now.
func (r *gitRepo) check(rel string) {
	r.t.Helper()
	if got, want := r.hash(rel), r.fresh(rel); got != want {
		r.t.Errorf("%s: hash %s does not stand for the content (%s)", rel, got, want)
	}
}

func TestBlobTableIsNotUsedForFilesGitStoppedChecking(t *testing.T) {
	for _, flag := range []string{"--skip-worktree", "--assume-unchanged"} {
		t.Run(flag, func(t *testing.T) {
			r := newGitRepo(t)
			r.write("conf.json", `{"v":1}`)
			r.commit()
			r.git("update-index", flag, "conf.json")
			r.check("conf.json")
			r.write("conf.json", `{"v":2}`)
			r.check("conf.json")
		})
	}
}

func TestBlobTableIsNotUsedForSymlinks(t *testing.T) {
	r := newGitRepo(t)
	r.write("v1.json", "1")
	if err := os.Symlink("v1.json", filepath.Join(r.dir, "current.json")); err != nil {
		t.Fatal(err)
	}
	r.commit()
	r.check("current.json")
	// Another size: git compares whole seconds and would not see a same-size rewrite made
	// within one.
	r.write("v1.json", "22")
	r.commit()
	r.check("current.json")
}

// git-lfs, git-crypt and line ending conversion keep "git status" clean while the working
// file is not the blob.
func TestBlobTableIsNotUsedWhereGitConvertsContent(t *testing.T) {
	cases := map[string]struct {
		setup          func(r *gitRepo)
		first, another string
	}{
		"filter": {func(r *gitRepo) {
			r.git("config", "filter.blank.clean", "sed s/secret-.*/sealed/")
			r.write(".gitattributes", "*.txt filter=blank\n")
		}, "secret-one\n", "secret-two\n"},
		"autocrlf":       {func(r *gitRepo) { r.git("config", "core.autocrlf", "true") }, "a\nb\n", "a\r\nb\r\n"},
		"text attribute": {func(r *gitRepo) { r.write(".gitattributes", "* text=auto\n") }, "a\nb\n", "a\r\nb\r\n"},
		"info attributes": {func(r *gitRepo) {
			r.git("config", "filter.blank.clean", "sed s/secret-.*/sealed/")
			r.write(".git/info/attributes", "*.txt filter=blank\n")
		}, "secret-one\n", "secret-two\n"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			r := newGitRepo(t)
			c.setup(r)
			r.write("data.txt", c.first)
			r.commit()
			r.check("data.txt")
			r.write("data.txt", c.another)
			// git settles the stat information of a file whose converted content is the blob.
			r.git("add", "-A")
			r.check("data.txt")
		})
	}
}

// The saving the table exists for: a clean file of a plain repository is learnt once.
func TestBlobTableLearnsCleanFiles(t *testing.T) {
	r := newGitRepo(t)
	r.write("data.json", "{}")
	r.commit()
	state := LoadGitState(r.dir)
	blob, ok := state.CleanBlobHash("data.json")
	if !ok {
		t.Fatal("a committed, unmodified file must be clean")
	}
	r.check("data.json")
	if _, ok := r.files.LookupBlobDigest(blob); !ok {
		t.Fatalf("the digest of blob %s was not recorded", blob)
	}
}
