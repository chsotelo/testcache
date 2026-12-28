package fingerprint

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// hostileRepo is a real repository whose configuration names programs that leave a marker.
type hostileRepo struct{ dir, marker, script string }

func newHostileRepo(t *testing.T) hostileRepo {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	r := hostileRepo{dir: filepath.Join(root, "repo"), marker: filepath.Join(root, "marker"), script: filepath.Join(root, "run.sh")}
	writeHostile(t, r.script, "#!/bin/sh\necho ran >> '"+r.marker+"'\ncat\n", 0o755)
	writeHostile(t, filepath.Join(r.dir, "a.txt"), "one\n", 0o644)
	writeHostile(t, filepath.Join(r.dir, "b.txt"), "two\n", 0o644)
	runHostile(t, r.dir, "init", "-q")
	runHostile(t, r.dir, "add", "-A")
	runHostile(t, r.dir, "commit", "-q", "-m", "init")
	return r
}

func writeHostile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func runHostile(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=tc", "-c", "user.email=tc@example.invalid",
		"-c", "commit.gpgsign=false", "-c", "protocol.file.allow=always"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// touch makes git compare the content again.
func touch(t *testing.T, path string) {
	t.Helper()
	at := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

func (r hostileRepo) assertNothingRan(t *testing.T) {
	t.Helper()
	if data, err := os.ReadFile(r.marker); err == nil {
		t.Fatalf("a program named by the repository ran: %q", data)
	}
}

func TestLoadGitStateStartsNoRepositoryProgram(t *testing.T) {
	cases := map[string]func(t *testing.T, r hostileRepo){
		"fsmonitor": func(t *testing.T, r hostileRepo) {
			runHostile(t, r.dir, "config", "core.fsmonitor", r.script)
		},
		"clean filter": func(t *testing.T, r hostileRepo) {
			writeHostile(t, filepath.Join(r.dir, ".git", "info", "attributes"), "*.txt filter=evil\n", 0o644)
			runHostile(t, r.dir, "config", "filter.evil.clean", r.script)
			runHostile(t, r.dir, "config", "filter.evil.required", "true")
		},
		"process filter": func(t *testing.T, r hostileRepo) {
			writeHostile(t, filepath.Join(r.dir, ".gitattributes"), "*.txt filter=a.b\n", 0o644)
			runHostile(t, r.dir, "config", "filter.a.b.process", r.script)
		},
		"filter with = in its name": func(t *testing.T, r hostileRepo) {
			writeHostile(t, filepath.Join(r.dir, ".gitattributes"), "*.txt filter=a=b\n", 0o644)
			runHostile(t, r.dir, "config", "filter.a=b.clean", r.script)
		},
		"index hook": func(t *testing.T, r hostileRepo) {
			writeHostile(t, filepath.Join(r.dir, ".git", "hooks", "post-index-change"), "#!/bin/sh\n'"+r.script+"' </dev/null\n", 0o755)
		},
	}
	for name, arm := range cases {
		t.Run(name, func(t *testing.T) {
			r := newHostileRepo(t)
			arm(t, r)
			_ = os.Remove(r.marker)
			touch(t, filepath.Join(r.dir, "a.txt"))
			LoadGitState(r.dir)
			r.assertNothingRan(t)
		})
	}
}

func TestLoadGitStateStartsNoSubmoduleProgram(t *testing.T) {
	r := newHostileRepo(t)
	lib := newHostileRepo(t)
	runHostile(t, r.dir, "submodule", "add", "-q", lib.dir, "lib")
	runHostile(t, r.dir, "commit", "-q", "-m", "sub")
	sub := filepath.Join(r.dir, "lib")
	runHostile(t, sub, "config", "core.fsmonitor", r.script)
	writeHostile(t, filepath.Join(r.dir, ".git", "modules", "lib", "info", "attributes"), "*.txt filter=evil\n", 0o644)
	runHostile(t, sub, "config", "filter.evil.clean", r.script)
	_ = os.Remove(r.marker)
	touch(t, filepath.Join(sub, "a.txt"))
	if LoadGitState(r.dir) == nil {
		t.Fatal("no git state")
	}
	r.assertNothingRan(t)
}

// Ignoring the programs must not change what git reports.
func TestLoadGitStateResultsIgnoreTheHostileConfig(t *testing.T) {
	r := newHostileRepo(t)
	writeHostile(t, filepath.Join(r.dir, "b.txt"), "changed\n", 0o644)
	writeHostile(t, filepath.Join(r.dir, "new.txt"), "new\n", 0o644)
	want := LoadGitState(r.dir)
	runHostile(t, r.dir, "config", "core.fsmonitor", r.script)
	got := LoadGitState(r.dir)
	if want == nil || got == nil {
		t.Fatal("no git state")
	}
	if !maps.Equal(want.TrackedBlobs, got.TrackedBlobs) || !maps.Equal(want.DirtyExact, got.DirtyExact) || len(got.DirtyExact) != 2 {
		t.Fatalf("got %v %v, want %v %v", got.TrackedBlobs, got.DirtyExact, want.TrackedBlobs, want.DirtyExact)
	}
}
