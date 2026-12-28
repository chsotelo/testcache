package faults_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// smallVolume mounts a few megabytes that can be filled up. It needs no root.
func smallVolume(t *testing.T, dir string) string {
	t.Helper()
	image := filepath.Join(dir, "small.dmg")
	mount := filepath.Join(dir, "small")
	if err := os.MkdirAll(mount, 0o755); err != nil {
		t.Fatal(err)
	}
	create := exec.Command("hdiutil", "create", "-size", "4m", "-fs", "HFS+", "-volname", "tcfaults", image)
	if out, err := create.CombinedOutput(); err != nil {
		t.Skipf("cannot create a disk image: %v: %s", err, out)
	}
	attach := exec.Command("hdiutil", "attach", "-nobrowse", "-mountpoint", mount, image)
	if out, err := attach.CombinedOutput(); err != nil {
		t.Skipf("cannot attach a disk image: %v: %s", err, out)
	}
	t.Cleanup(func() {
		if out, err := exec.Command("hdiutil", "detach", "-force", mount).CombinedOutput(); err != nil {
			t.Errorf("detach %s: %v: %s", mount, err, out)
		}
	})
	return mount
}

// fill leaves about free bytes on the volume and returns the filler.
func fill(t *testing.T, mount string, free int) string {
	t.Helper()
	filler := filepath.Join(mount, "filler")
	f, err := os.Create(filler)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	chunk := make([]byte, 4096)
	written := 0
	for {
		n, err := f.Write(chunk)
		written += n
		if err != nil {
			break
		}
	}
	if err := f.Truncate(int64(max(0, written-free))); err != nil {
		t.Fatal(err)
	}
	return filler
}

// TestDiskFull fills the volume that holds the cache, at several amounts left.
func TestDiskFull(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("covered by TestFileSizeLimit: no disk image without root on " + runtime.GOOS)
	}
	p := newProject(t)
	mount := smallVolume(t, p.root)
	p.setCache(filepath.Join(mount, "cache"))

	budgets := []int{0, 96 << 10, 384 << 10}
	if long() {
		budgets = []int{0, 4 << 10, 8 << 10, 16 << 10, 24 << 10, 32 << 10, 48 << 10, 64 << 10, 96 << 10, 128 << 10, 256 << 10}
	}
	for _, free := range budgets {
		if err := os.RemoveAll(p.cache); err != nil {
			t.Fatal(err)
		}
		filler := fill(t, mount, free)
		first := p.tc()
		if first.code != 0 {
			t.Fatalf("cold run with %d bytes free: exit %d\n%s", free, first.code, first.tail())
		}
		t.Logf("%d bytes free, %d entries stored\n%.600s", free, len(p.files(inDir("entries"))), first.out)
		restore := p.breakSource()
		p.same(1, fmt.Sprintf("broken source with %d bytes free", free))
		restore()
		if err := os.Remove(filler); err != nil {
			t.Fatal(err)
		}
		p.recovered()
	}
}

// TestDiskFillsDuringRun: the volume has room when the run starts and none when it saves.
func TestDiskFillsDuringRun(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("needs a disk image")
	}
	p := newProject(t)
	mount := smallVolume(t, p.root)
	p.setCache(filepath.Join(mount, "cache"))
	marker := p.slowTest(1500 * time.Millisecond)

	run := p.start(p.tcCmd("vitest", "run"))
	run.waitFile(marker)
	filler := fill(t, mount, 0)
	got := run.wait()
	if err := os.Remove(filler); err != nil {
		t.Fatal(err)
	}
	p.remove("tests/slow.test.ts")
	p.recovered()
	// Plain Vitest passes these tests: only tc's own files have no room.
	if got.code != 0 {
		t.Fatalf("a disk that fills during the run fails passing tests, exit %d\n%s", got.code, got.tail())
	}
}

// TestFileSizeLimit makes every write past a few kilobytes fail, tc's and Vitest's alike.
func TestFileSizeLimit(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("covered by TestDiskFull")
	}
	p := newProject(t)
	limited := func(blocks int, command string) result {
		script := fmt.Sprintf(`trap "" XFSZ; ulimit -f %d; exec %s`, blocks, command)
		return p.start(p.command("sh", "-c", script, tcBinary)).wait()
	}
	for _, blocks := range []int{0, 1, 8} {
		if err := os.RemoveAll(p.cache); err != nil {
			t.Fatal(err)
		}
		plain := limited(blocks, "node_modules/.bin/vitest run")
		if got := limited(blocks, `"$0" vitest run`); got.code != plain.code {
			t.Fatalf("ulimit -f %d: tc exit %d, plain %d\n%s", blocks, got.code, plain.code, got.tail())
		}
		p.recovered()
	}
}
