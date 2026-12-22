package cache

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chsotelo/testcache/internal/lock"
)

func putFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func mustExist(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("expected %s to exist: %v", path, err)
	}
}

func skipAsRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("permissions do not bind root")
	}
}

// A file that cannot be read says nothing about its content and must not be deleted.
func TestUnreadableFilesAreMissesAndStay(t *testing.T) {
	skipAsRoot(t)
	store := NewStore(t.TempDir(), "/tmp/io-repo")
	paths := map[string]func(){
		store.entryPath("k"): func() {
			if e, err := store.LoadEntry("k"); e != nil || err != nil {
				t.Fatalf("LoadEntry: %v %v", e, err)
			}
		},
		store.depsPath("b"):         func() { _, _ = store.LoadDeps("b") },
		store.discoveryPath("d"):    func() { store.LoadDiscovery("d") },
		store.metaPath("a.test.ts"): func() { store.LoadTestMeta("a.test.ts") },
		store.configInputsPath("c"): func() { store.LoadConfigInputs("c") },
		filepath.Join(store.RepoDir, fileStatsName): func() {
			if _, err := store.LoadStats(); err == nil {
				t.Fatal("unreadable stats must be an error, or they get overwritten")
			}
		},
	}
	for path, load := range paths {
		putFile(t, path, "{}")
		// A file without read permission: tc's own tightening does not add it back.
		if err := os.Chmod(path, 0o000); err != nil {
			t.Fatal(err)
		}
		load()
		mustExist(t, path)
	}
}

func TestQuarantineSurvivesFormatsAndReadProblems(t *testing.T) {
	store := NewStore(t.TempDir(), "/tmp/quarantine-repo")
	legacy := filepath.Join(store.RepoDir, legacyQuarantineName)
	putFile(t, legacy, `{"formatVersion":"tc/v12","entries":[{"testFile":"a.test.ts","date":"d"}]}`)
	list, err := store.LoadQuarantine()
	if err != nil || len(list) != 1 {
		t.Fatalf("list of another format was dropped: %+v %v", list, err)
	}
	mustExist(t, legacy)

	if err := store.AddQuarantine(QuarantineEntry{TestFile: "b.test.ts", Project: "unit"}); err != nil {
		t.Fatal(err)
	}
	if list, err = store.LoadQuarantine(); err != nil || len(list) != 2 {
		t.Fatalf("adding lost an entry: %+v %v", list, err)
	}

	current := filepath.Join(store.RepoDir, fileQuarantineName)
	if os.Geteuid() != 0 {
		if err := os.Chmod(current, 0o000); err != nil {
			t.Fatal(err)
		}
		if _, err := store.LoadQuarantine(); err == nil {
			t.Fatal("an unreadable list must be an error, not an empty list")
		}
		if err := store.AddQuarantine(QuarantineEntry{TestFile: "c.test.ts"}); err == nil {
			t.Fatal("adding to an unreadable list must not replace it")
		}
		if err := os.Chmod(current, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, content := range []string{"", "{}", "null"} {
		putFile(t, current, content)
		if _, err := store.LoadQuarantine(); !errors.Is(err, ErrQuarantineCorrupt) {
			t.Fatalf("content %q: want ErrQuarantineCorrupt, got %v", content, err)
		}
	}
	kept, _ := filepath.Glob(filepath.Join(store.RepoDir, "*"+corruptSuffix))
	if len(kept) != 3 {
		t.Fatalf("want 3 files kept aside, got %v", kept)
	}
}

func TestQuarantineByProjectAndByFile(t *testing.T) {
	store := NewStore(t.TempDir(), "/tmp/quarantine-projects")
	for _, project := range []string{"unit", "e2e"} {
		if err := store.AddQuarantine(QuarantineEntry{TestFile: "a.test.ts", Project: project}); err != nil {
			t.Fatal(err)
		}
	}
	if ok, err := store.RemoveQuarantinePair("unit", "a.test.ts"); !ok || err != nil {
		t.Fatalf("remove pair: %v %v", ok, err)
	}
	if err := store.AddQuarantine(QuarantineEntry{TestFile: "a.test.ts", Project: "unit"}); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.RemoveQuarantine("a.test.ts"); !ok || err != nil {
		t.Fatalf("remove file: %v %v", ok, err)
	}
	if list, err := store.LoadQuarantine(); err != nil || len(list) != 0 {
		t.Fatalf("clearing by file must clear every project: %+v %v", list, err)
	}
}

func TestCleanAllRemovesOnlyWhatTCCreated(t *testing.T) {
	base := filepath.Join(t.TempDir(), "shared")
	store := NewStore(base, "/tmp/clean-repo")
	if err := store.SaveEntry(Entry{FullKey: "k", BaseKey: "b", TestFile: "a", Passed: true}); err != nil {
		t.Fatal(err)
	}
	putFile(t, filepath.Join(base, "runs.jsonl"), "{}\n")
	putFile(t, filepath.Join(base, "docs", "thesis.txt"), "mine")
	putFile(t, filepath.Join(base, "notes.txt"), "mine")
	if err := store.Clean(true); err != nil {
		t.Fatal(err)
	}
	mustExist(t, filepath.Join(base, "docs", "thesis.txt"))
	mustExist(t, filepath.Join(base, "notes.txt"))
	for _, gone := range []string{store.RepoDir, filepath.Join(base, "runs.jsonl")} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("%s should be gone: %v", gone, err)
		}
	}
}

func TestCleanRefusesACacheInUse(t *testing.T) {
	store := NewStore(t.TempDir(), "/tmp/busy-repo")
	runtime := filepath.Join(store.RuntimeDir(), "worker-hooks.cjs")
	putFile(t, runtime, "x")
	run, err := store.HoldForRun()
	if err != nil {
		t.Fatal(err)
	}
	for _, all := range []bool{false, true} {
		if err := store.Clean(all); !errors.Is(err, ErrCacheInUse) {
			t.Fatalf("Clean(%v) during a run: %v", all, err)
		}
		mustExist(t, runtime)
	}
	if n := RemoveIdleRepositories(store.BaseDir, "other", time.Nanosecond, time.Now().Add(time.Hour), nil); n != 0 {
		t.Fatal("removed the cache of a running repository as idle")
	}
	mustExist(t, runtime)
	if err := run.Release(); err != nil {
		t.Fatal(err)
	}
	if err := store.Clean(false); err != nil {
		t.Fatal(err)
	}
}

func TestGCRemovesUnusedKeyLocksOnly(t *testing.T) {
	store := NewStore(t.TempDir(), "/tmp/locks-repo")
	old := time.Now().Add(-48 * time.Hour)
	aged := func(name string) string {
		p := filepath.Join(store.LocksDir(), name)
		putFile(t, p, "")
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
		return p
	}
	unused, discover, other := aged("key-unused.lock"), aged("discover-x.lock"), aged("stats.lock")
	heldPath := aged("key-held.lock")
	held, err := lock.Acquire(heldPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Release() }()
	if _, err := store.RunGC(GCOptions{Blocking: true}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{unused, discover} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("%s not collected: %v", p, err)
		}
	}
	mustExist(t, other)
	mustExist(t, heldPath)
}

func TestGCStampFromTheFutureIsIgnored(t *testing.T) {
	store := NewStore(t.TempDir(), "/tmp/stamp-repo")
	stamp := filepath.Join(store.RepoDir, gcStampName)
	putFile(t, stamp, "x")
	future := time.Now().Add(240 * time.Hour)
	if err := os.Chtimes(stamp, future, future); err != nil {
		t.Fatal(err)
	}
	if _, ran := store.MaybeRunOpportunisticGC(1<<30, 30); !ran {
		t.Fatal("a stamp from the future disabled gc")
	}
}

func modeOf(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

func TestCacheIsPrivateAndOldModesAreTightened(t *testing.T) {
	base := filepath.Join(t.TempDir(), "cache")
	store := NewStore(base, "/tmp/private-repo")
	if err := store.SaveEntry(Entry{FullKey: "k", BaseKey: "b", TestFile: "a", Passed: true}); err != nil {
		t.Fatal(err)
	}
	entry := store.entryPath("k")
	for path, want := range map[string]os.FileMode{base: 0o700, store.RepoDir: 0o700, entry: 0o600} {
		if got := modeOf(t, path); got != want {
			t.Fatalf("%s: mode %o, want %o", path, got, want)
		}
	}
	for path, mode := range map[string]os.FileMode{base: 0o755, store.RepoDir: 0o755, entry: 0o644} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	again := NewStore(base, "/tmp/private-repo")
	if _, err := again.LoadEntry("k"); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]os.FileMode{base: 0o700, store.RepoDir: 0o700, entry: 0o600} {
		if got := modeOf(t, path); got != want {
			t.Fatalf("%s not tightened: mode %o, want %o", path, got, want)
		}
	}
}

func TestSharedCacheRootKeepsItsMode(t *testing.T) {
	base := t.TempDir()
	putFile(t, filepath.Join(base, "someone-elses.txt"), "x")
	if err := os.Chmod(base, 0o755); err != nil {
		t.Fatal(err)
	}
	NewStore(base, "/tmp/shared-root")
	if got := modeOf(t, base); got != 0o755 {
		t.Fatalf("changed the mode of a shared directory to %o", got)
	}
}

func TestEnvValueHashIsKeyedAndStable(t *testing.T) {
	base := t.TempDir()
	first := NewStore(base, "/tmp/env-a").HashEnvValue("hunter2secret")
	second := NewStore(base, "/tmp/env-b").HashEnvValue("hunter2secret")
	elsewhere := NewStore(t.TempDir(), "/tmp/env-a").HashEnvValue("hunter2secret")
	if first == "" || first != second || first == elsewhere || strings.Contains(first, "hunter2") {
		t.Fatalf("hashes: %q %q %q", first, second, elsewhere)
	}
	if got := modeOf(t, filepath.Join(base, envKeyFile)); got != 0o600 {
		t.Fatalf("key mode %o", got)
	}
}

func TestSweepRemovesOldFormatsInEveryRepo(t *testing.T) {
	base := t.TempDir()
	here, there := NewStore(base, "/tmp/sweep-a"), NewStore(base, "/tmp/sweep-b")
	oldMeta := `{"formatVersion":"tc/v1","testFile":"a.test.ts","allowEnv":[{"key":"T","value":"hunter2secret","set":true}]}`
	var gone []string
	for _, s := range []*Store{here, there} {
		entry, deps := s.entryPath("old"), s.depsPath("old")
		putFile(t, entry, `{"formatVersion":"tc/v1"}`)
		putFile(t, deps, `{"formatVersion":"tc/v1"}`)
		putFile(t, s.metaPath("a.test.ts"), oldMeta)
		gone = append(gone, entry, deps)
		if err := s.SaveEntry(Entry{FullKey: "new", BaseKey: "b", TestFile: "a", Passed: true}); err != nil {
			t.Fatal(err)
		}
	}
	quarantine := filepath.Join(there.RepoDir, legacyQuarantineName)
	putFile(t, quarantine, `{"formatVersion":"tc/v1","entries":[]}`)

	here.SweepOldFormats()

	for _, p := range gone {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("%s not swept: %v", p, err)
		}
	}
	for _, s := range []*Store{here, there} {
		data, err := os.ReadFile(s.metaPath("a.test.ts"))
		if err != nil || strings.Contains(string(data), "hunter2secret") {
			t.Fatalf("old value left on disk: %s %v", data, err)
		}
		if _, old := s.LoadTestMeta("a.test.ts"); old != "tc/v1" {
			t.Fatalf("explain can no longer tell the format changed: %q", old)
		}
		if e, err := s.LoadEntry("new"); e == nil || err != nil {
			t.Fatalf("current entry swept: %v", err)
		}
	}
	mustExist(t, quarantine)
}
