package faults_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// failingProgram replaces path with a program that always exits 3.
func failingProgram(t *testing.T, path string) {
	t.Helper()
	_ = os.Remove(path)
	writeFile(t, path, "#!/bin/sh\necho broken >&2\nexit 3\n")
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

// compare runs plain Vitest and tc on a warm cache that no longer matches the machine.
func compare(t *testing.T, p *project, what string) {
	t.Helper()
	plain := p.plain()
	if plain.code == 0 {
		t.Fatalf("%s: the case does not make plain vitest fail", what)
	}
	got := p.tc()
	t.Logf("%s: plain vitest exit %d, tc exit %d", what, plain.code, got.code)
	if got.code != plain.code {
		t.Errorf("%s: tc exit %d, plain vitest exit %d\n%s", what, got.code, plain.code, got.tail())
	}
}

func TestNodeMissingOrFailing(t *testing.T) {
	for _, name := range []string{"missing", "failing"} {
		t.Run(name, func(t *testing.T) {
			parallel(t)
			p := newProject(t)
			p.same(0, "cold run")
			healthy := p.env

			bin := filepath.Join(p.root, "bin")
			if name == "failing" {
				failingProgram(t, filepath.Join(bin, "node"))
			}
			// Nothing but the system directories, which hold no Node.
			p.env = append(healthy[:len(healthy):len(healthy)], "PATH="+bin+":/usr/bin:/bin")
			compare(t, p, "node "+name)
			p.env = healthy
			p.recovered()
		})
	}
}

// TestVitestLinkMissing: without node_modules/.bin/vitest tc hands the run to the installed
// package, so a broken source must still fail and nothing may be replayed.
func TestVitestLinkMissing(t *testing.T) {
	parallel(t)
	p := newProject(t)
	p.same(0, "cold run")
	p.remove("node_modules/.bin/vitest")
	if got := p.tc(); got.code != 0 || strings.Contains(got.out, "(cached)") {
		t.Fatalf("want an uncached pass, exit %d\n%s", got.code, got.tail())
	}
	restore := p.breakSource()
	p.same(1, "broken source without the .bin link")
	restore()
}

func TestVitestBinaryReplacedByFailingOne(t *testing.T) {
	parallel(t)
	p := newProject(t)
	p.same(0, "cold run")
	failingProgram(t, filepath.Join(p.dir, "node_modules", ".bin", "vitest"))
	compare(t, p, "vitest binary replaced by a failing one")
}

func TestNodeModulesRemovedBetweenRuns(t *testing.T) {
	parallel(t)
	p := newProject(t)
	p.same(0, "cold run")
	p.remove("node_modules")
	if got := p.tc(); got.code == 0 {
		t.Fatalf("tc exited 0 without node_modules\n%s", got.tail())
	}
	p.linkModules(fixtureDir(t))
	p.recovered()
}

// TestModificationTimeInTheFuture: the change time cannot be set, so only the mtime lies.
func TestModificationTimeInTheFuture(t *testing.T) {
	parallel(t)
	p := newProject(t)
	source := filepath.Join(p.dir, "src", "usedByB.ts")
	future := time.Now().Add(48 * time.Hour)
	stamp := func() {
		t.Helper()
		if err := os.Chtimes(source, future, future); err != nil {
			t.Fatal(err)
		}
	}
	stamp()
	p.same(0, "cold run with a future mtime")
	// Past the settle time of the file-hash cache.
	time.Sleep(2100 * time.Millisecond)
	p.same(0, "warm run with a future mtime")
	// brokenB has the size of the original.
	p.write("src/usedByB.ts", brokenB)
	stamp()
	p.same(1, "edit that keeps size and future mtime")
}
