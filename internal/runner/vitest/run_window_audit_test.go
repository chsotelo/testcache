package vitest

import (
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chsotelo/testcache/internal/cache"
	"github.com/chsotelo/testcache/internal/fingerprint"
	"github.com/chsotelo/testcache/internal/runlog"
)

// unitEnv is a run environment over a plain directory, for what needs no Node.
func unitEnv(t *testing.T) (*runEnv, string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store := cache.NewStore(t.TempDir(), root)
	env := &runEnv{
		store:  store,
		hasher: fingerprint.NewHasher(root, nil, nil),
		proj:   ProjectInfo{RepoRoot: root, ProjectRoot: root},
		log:    runlog.NewLogger(nil, io.Discard, false),
	}
	env.quarantine = loadQuarantineIndex(store)
	env.cfgInputsKey = cache.ConfigInputsKey(".", "", "", "")
	if err := env.loadBaseInputs(); err != nil {
		t.Fatal(err)
	}
	return env, root
}

func (e *runEnv) stateFor(t *testing.T, root, rel, content string) *targetState {
	t.Helper()
	abs := filepath.Join(root, filepath.FromSlash(rel))
	writeProjectFile(t, root, rel, content)
	hash, err := e.hasher.HashDependency(abs)
	if err != nil {
		t.Fatal(err)
	}
	return &targetState{
		absPath: abs, relPath: rel, fileHash: hash,
		baseKey: computeTargetBaseKey(e, ParsedArgs{}, baseKeyTarget{absPath: abs, fileHash: hash}),
	}
}

// afterStart lets the coarse clock files are stamped with move past the start of a window.
func afterStart() { time.Sleep(30 * time.Millisecond) }

func rejectAfter(t *testing.T, dep string, module bool, prepare, during func(root string)) string {
	t.Helper()
	env, root := unitEnv(t)
	st := env.stateFor(t, root, "a.test.ts", "test")
	prepare(root)
	afterStart()
	win := openRunWindow(env, []*targetState{st})
	// What the hooks report: the input was there before the run when it was read.
	if abs := filepath.Join(root, filepath.FromSlash(dep)); fileExists(abs) {
		win.notePresent([]string{abs})
	}
	afterStart()
	during(root)
	deps, ok := env.hashDepPaths([]string{dep})
	if !ok {
		t.Fatalf("cannot hash %s", dep)
	}
	in := moduleInputs{st: st, deps: deps}
	if module {
		in.modules = map[string]struct{}{dep: {}}
	}
	return win.rejectModule(env, in)
}

func TestRunWindowRejectsWhatChangedUnderTheRun(t *testing.T) {
	create := func(rel string) func(string) {
		return func(root string) { writeProjectFile(t, root, rel, "one") }
	}
	nothing := func(string) {}
	remove := func(rel string) func(string) {
		return func(root string) {
			if err := os.RemoveAll(filepath.Join(root, rel)); err != nil {
				t.Fatal(err)
			}
		}
	}
	// A file prepared elsewhere, with an old modification time, moved over the dependency.
	swapOld := func(root string) {
		from := filepath.Join(root, "staged")
		old := time.Now().Add(-240 * time.Hour)
		if err := os.Chtimes(from, old, old); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(from, filepath.Join(root, "src", "dep.ts")); err != nil {
			t.Fatal(err)
		}
	}
	both := func(root string) { create("src/dep.ts")(root); create("staged")(root) }
	cases := []struct {
		name            string
		dep             string
		module          bool
		prepare, during func(string)
		rejected        bool
	}{
		{"untouched", "src/dep.ts", true, create("src/dep.ts"), nothing, false},
		{"loaded module deleted", "src/dep.ts", true, create("src/dep.ts"), remove("src/dep.ts"), true},
		{"read file deleted", "src/data.json", false, create("src/data.json"), remove("src/data.json"), true},
		{"read directory deleted", "src/x/data.json", false, create("src/x/data.json"), remove("src"), true},
		{"probe of a file that never was", "src/absent.json", false, create("src/dep.ts"), nothing, false},
		{"file missing in a directory the run writes to", "src/absent.json", false, create("src/dep.ts"), create("src/output.txt"), false},
		{"file the run made and removed", "src/tmp.json", false, create("src/dep.ts"), func(root string) {
			create("src/tmp.json")(root)
			remove("src/tmp.json")(root)
		}, false},
		{"snapshot missing all along", "__snapshots__/a.test.ts.snap", false, nothing, create("other.txt"), false},
		{"moved over with an old mtime", "src/dep.ts", true, both, swapOld, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			reason := rejectAfter(t, c.dep, c.module, c.prepare, c.during)
			if (reason != "") != c.rejected {
				t.Fatalf("rejected=%v, want %v (%q)", reason != "", c.rejected, reason)
			}
		})
	}
}

// The margin the release build uses: an input changed just before the run is not trusted,
// one that has rested is, whatever its modification time says.
func TestRunWindowMargin(t *testing.T) {
	saved := freshInputMargin
	freshInputMargin = 2 * time.Second
	t.Cleanup(func() { freshInputMargin = saved })

	env, root := unitEnv(t)
	st := env.stateFor(t, root, "a.test.ts", "test")
	future := time.Now().Add(240 * time.Hour)
	if err := os.Chtimes(st.absPath, future, future); err != nil {
		t.Fatal(err)
	}
	if reason := openRunWindow(env, nil).rejectModule(env, moduleInputs{st: st}); reason == "" {
		t.Fatal("a file changed just before the run was trusted")
	}
	time.Sleep(freshInputMargin + 100*time.Millisecond)
	if reason := openRunWindow(env, nil).rejectModule(env, moduleInputs{st: st}); reason != "" {
		t.Fatalf("a rested file dated in the future is never cached: %s", reason)
	}
}
