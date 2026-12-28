package faults_test

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestSaveErrorDoesNotHideALaterFailure: one record that cannot be written must not stop tc
// from dropping the cached pass of a file that fails in the same run.
func TestSaveErrorDoesNotHideALaterFailure(t *testing.T) {
	parallel(t)
	p := newProject(t)
	// b passes until the deadline: a result that changes with nothing tc can see, which is
	// what revalidation is there to catch.
	deadline := time.Now().Add(5 * time.Second)
	p.write("tests/b.test.ts", fmt.Sprintf(`import { expect, it } from 'vitest';

it('passes until the deadline', async () => {
  await new Promise((done) => setTimeout(done, 700));
  expect(Date.now()).toBeLessThan(%d);
});
`, deadline.UnixMilli()))
	p.same(0, "cold run")

	// The record of a cannot be replaced any more: a directory is in its place.
	blocked := 0
	for _, file := range p.files(inDir("deps")) {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(data, []byte("a.test.ts")) {
			continue
		}
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(file, "occupied"), "x")
		// tc narrows what it reads to the mode of a file, which a directory cannot be removed with.
		t.Cleanup(func() { _ = os.Chmod(file, 0o700) })
		blocked++
	}
	if blocked != 1 {
		t.Fatalf("expected one dependency record for a.test.ts, found %d", blocked)
	}

	time.Sleep(time.Until(deadline))
	config := filepath.Join(p.config, "config.json")
	writeFile(t, config, `{"revalidateRate":1}`)
	failed := p.same(1, "revalidation of the file that now fails")
	writeFile(t, config, `{"revalidateRate":0}`)

	if !strings.Contains(failed.out, "failed to save cache entries") {
		t.Fatalf("the save error did not happen\n%s", failed.tail())
	}
	if got := p.tc(); got.code == 0 {
		t.Fatalf("a save error leaves the pass of a file that just failed, and it is replayed\n%s", got.tail())
	}
}
