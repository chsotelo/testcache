package faults_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// setTreeWritable changes every directory and file under root, deepest first.
func setTreeWritable(root string, writable bool) {
	var paths []string
	_ = filepath.WalkDir(root, func(path string, _ fs.DirEntry, err error) error {
		if err == nil {
			paths = append(paths, path)
		}
		return nil
	})
	for _, path := range slices.Backward(paths) {
		info, err := os.Lstat(path)
		if err != nil {
			continue
		}
		mode := info.Mode().Perm() &^ 0o222
		if writable {
			mode |= 0o200
		}
		_ = os.Chmod(path, mode)
	}
}

func readOnlyCache(t *testing.T, p *project) (restore func()) {
	t.Helper()
	restore = func() { setTreeWritable(p.cache, true) }
	setTreeWritable(p.cache, false)
	t.Cleanup(restore)
	return restore
}

func TestReadOnlyCacheBeforeRun(t *testing.T) {
	parallel(t)
	p := newProject(t)
	p.same(0, "cold run")
	restoreCache := readOnlyCache(t, p)

	p.same(0, "warm run on a read-only cache")
	restoreSource := p.breakSource()
	p.same(1, "broken source on a read-only cache")

	verify := p.start(p.tcCmd("verify")).wait()
	if verify.code == 0 {
		t.Fatalf("tc verify passed over a broken source\n%s", verify.tail())
	}
	restoreSource()
	// verify cannot run its files without a runtime directory: failing is fine, silence is not.
	verify = p.start(p.tcCmd("verify")).wait()
	t.Logf("tc verify on a read-only cache: exit %d\n%s", verify.code, verify.tail())
	if verify.code != 0 && verify.out == "" {
		t.Fatal("tc verify failed without saying why")
	}

	restoreCache()
	p.recovered()
}

func TestReadOnlyCacheDuringRun(t *testing.T) {
	parallel(t)
	p := newProject(t)
	marker := p.slowTest(1500 * time.Millisecond)
	run := p.start(p.tcCmd("vitest", "run"))
	run.waitFile(marker)
	restoreCache := readOnlyCache(t, p)
	got := run.wait()
	restoreCache()
	p.remove("tests/slow.test.ts")
	p.recovered()
	// Plain Vitest passes these tests: only tc's report file cannot be written.
	if got.code != 0 {
		t.Fatalf("a cache made read-only during the run fails passing tests, exit %d\n%s", got.code, got.tail())
	}
}

func TestCacheDeletedDuringRun(t *testing.T) {
	parallel(t)
	p := newProject(t)
	marker := p.slowTest(1500 * time.Millisecond)
	// With one worker at a time, some files get theirs after the cache is gone.
	p.write("tests/slowest.test.ts", "import { it } from 'vitest';\nit('and another', () => new Promise((done) => setTimeout(done, 1500)), 30000);\n")
	p.write("tests/slower.test.ts", "import { it } from 'vitest';\nit('takes a while too', () => new Promise((done) => setTimeout(done, 1500)), 30000);\n")
	run := p.start(p.tcCmd("vitest", "run", "--maxWorkers=1"))
	run.waitFile(marker)
	// Like rm -rf: a file created behind the walk makes an attempt fail.
	var err error
	for range 5 {
		if err = os.RemoveAll(p.cache); err == nil {
			break
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	got := run.wait()
	p.remove("tests/slow.test.ts")
	p.remove("tests/slower.test.ts")
	p.remove("tests/slowest.test.ts")
	p.recovered()
	// A worker that writes its record while the directory goes away must not fail its suite.
	if got.code != 0 {
		t.Fatalf("deleting the cache during the run fails passing tests, exit %d\n%s", got.code, got.tail())
	}
}
