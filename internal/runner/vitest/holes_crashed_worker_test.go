package vitest

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const crashTarget = "tests/crash.test.ts"

// When a worker dies (out of memory, a native crash) Vitest leaves its file out of the report.
// The combined total then read "N passed (N)" next to a failed run, with the file missing.
func TestVitestCrashedWorkerIsInTheTotals(t *testing.T) {
	projDir, _ := setupFixtureCopy(t)
	assertVitestSummary(t, projDir, "tc: 2 files, 0 cached, 2 run")
	writeFixtureFile(t, filepath.Join(projDir, filepath.FromSlash(crashTarget)), `import { it } from 'vitest';
it('kills its worker', async () => {
  process.kill(process.pid, 'SIGKILL');
  await new Promise((resolve) => setTimeout(resolve, 5000));
});
`)
	code, out, _ := runVitestFixture(t, projDir, false)
	if code == 0 {
		t.Fatalf("a crashed worker must fail the run:\n%s", out)
	}
	if fixtureDirName() == "fixture-vitest3" {
		// Vitest 3 writes no report at all after a crash, so no total may be claimed.
		if !strings.Contains(out, "1 given to Vitest, which reported no result") || strings.Contains(out, "[tc total") {
			t.Fatalf("a run without a report must say so and print no total:\n%s", out)
		}
		return
	}
	for _, want := range []string{
		" Test Files  2 passed | 1 without result (3) [tc total: 2 cached + 1 run]",
		"tc: 3 files, 2 cached, 1 run",
		"tc: Vitest reported no result for 1 file (its worker crashed or the run stopped early): " + crashTarget,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
}

func TestFilesWithoutResult(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.json")
	report := `{"modules":[
	 {"testPath":"/p/a.test.ts","passed":true},
	 {"testPath":"/p/b.test.ts","projectName":"web","passed":true}]}`
	if err := os.WriteFile(path, []byte(report), 0o644); err != nil {
		t.Fatal(err)
	}
	misses := []*targetState{
		{absPath: "/p/a.test.ts", relPath: "a.test.ts"},
		{absPath: "/p/b.test.ts", relPath: "b.test.ts"}, // its project was not known before the run
		{absPath: "/p/b.test.ts", relPath: "[node] b.test.ts", project: projectIdentity{name: "node"}},
		{absPath: "/p/c.test.ts", relPath: "c.test.ts"},
	}
	want := []string{"[node] b.test.ts", "c.test.ts"}
	if got := filesWithoutResult(path, misses); !reflect.DeepEqual(got, want) {
		t.Fatalf("filesWithoutResult = %v, want %v", got, want)
	}
	if got := filesWithoutResult(filepath.Join(t.TempDir(), "none.json"), misses); got != nil {
		t.Fatalf("without a report nothing is known, got %v", got)
	}
}

func TestPrintMissingResultsNamesAFew(t *testing.T) {
	var out bytes.Buffer
	printMissingResults(&out, nil)
	if out.Len() != 0 {
		t.Fatalf("nothing is missing, got %q", out.String())
	}
	printMissingResults(&out, []string{"a", "b", "c", "d", "e", "f", "g"})
	if got := out.String(); !strings.Contains(got, "7 files") || !strings.Contains(got, "a, b, c, d, e and 2 more") {
		t.Fatalf("got %q", got)
	}
}
