package faults_test

import (
	"crypto/rand"
	"os"
	"path"
	"strings"
	"testing"
)

type damage struct {
	name  string
	apply func([]byte) []byte
}

var damages = []damage{
	{"truncated", func(b []byte) []byte { return b[:len(b)/2] }},
	{"random", func(b []byte) []byte {
		out := make([]byte, max(len(b), 64))
		_, _ = rand.Read(out)
		return out
	}},
}

func named(prefix string) func(string) bool {
	return func(rel string) bool { return strings.HasPrefix(path.Base(rel), prefix) }
}

func damageFiles(t *testing.T, files []string, d damage) {
	t.Helper()
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, d.apply(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// TestDamagedCache damages one kind of file at a time in a warm cache.
func TestDamagedCache(t *testing.T) {
	parallel(t)
	p := newProject(t)
	p.same(0, "cold run")
	// One broken run leaves the failure records next to the passing ones.
	restore := p.breakSource()
	p.same(1, "broken source")
	restore()
	p.same(0, "warm run")

	testMeta := func(rel string) bool { return inDir("meta")(rel) && !named("config-")(rel) }
	kinds := []struct {
		name string
		keep func(string) bool
		// create is a file made when the warm cache has none of this kind.
		create string
	}{
		{name: "entries", keep: inDir("entries")},
		{name: "deps", keep: inDir("deps")},
		{name: "test meta", keep: testMeta},
		{name: "config inputs", keep: named("config-")},
		{name: "discovery", keep: inDir("discovery")},
		{name: "stats", keep: named("stats.json")},
		{name: "quarantine", keep: named("quarantine"), create: "quarantine.json"},
		{name: "file hashes", keep: named("filehashes.json")},
		{name: "runtime scripts", keep: inDir("runtime")},
		{name: "root files", keep: func(rel string) bool { return !strings.Contains(rel, "/") }},
	}
	for i, kind := range kinds {
		for j, d := range damages {
			// The default run alternates the damage; the long one applies both to each kind.
			if !long() && j != i%len(damages) {
				continue
			}
			files := p.files(kind.keep)
			if len(files) == 0 && kind.create != "" {
				file := strings.TrimSuffix(p.files(named("stats.json"))[0], "stats.json") + kind.create
				writeFile(t, file, `{"entries":[]}`)
				files = []string{file}
			}
			if len(files) == 0 {
				t.Fatalf("no %s file in the cache", kind.name)
			}
			damageFiles(t, files, d)
			what := d.name + " " + kind.name
			restore := p.breakSource()
			p.same(1, "broken source with "+what)
			restore()
			p.same(0, "run with "+what)
			t.Logf("%s: %d files ok", what, len(files))
		}
	}
}
