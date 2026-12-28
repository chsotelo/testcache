package vitest

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"
	"time"

	"github.com/chsotelo/testcache/internal/cache"
	"github.com/chsotelo/testcache/internal/runner"
)

func savedEntry(workerMs, startupMs int64, workers int) *targetState {
	return &targetState{hit: &cache.Entry{WorkerMs: workerMs, StartupMs: startupMs, Workers: workers}}
}

func TestEstimateSaved(t *testing.T) {
	eight := func(worker, startup int64, workers int) []*targetState {
		out := make([]*targetState, 8)
		for i := range out {
			out[i] = savedEntry(worker, startup, workers)
		}
		return out
	}
	old := func(share, dur int64) *targetState {
		return &targetState{hit: &cache.Entry{WallShareMs: share, DurationMs: dur}}
	}
	cases := []struct {
		name    string
		hits    []*targetState
		files   int
		started bool
		want    int64
	}{
		{"nothing replayed", nil, 3, false, 0},
		{"one startup, not one per file", eight(100, 400, 8), 8, false, 500},
		{"vitest started: no startup", eight(100, 400, 8), 9, true, 100},
		{"never more than the files themselves", eight(40, 5000, 8), 8, false, 320},
		{"one worker", eight(100, 0, 1), 8, false, 800},
		{"fewer files than workers", []*targetState{savedEntry(500, 100, 8), savedEntry(500, 300, 8)}, 2, false, 600},
		{"unknown workers: the CPUs", eight(100, 0, 0), 8, false, 200},
		{"old entry: the smaller of share and duration", []*targetState{old(900, 50), old(20, 50), old(0, 30)}, 3, false, 100},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := estimateSaved(c.hits, savedRun{files: c.files, vitestStarted: c.started, cpus: 4}); got != c.want {
				t.Fatalf("saved %d, want %d", got, c.want)
			}
		})
	}
}

func TestRunStartup(t *testing.T) {
	mods := []reportModule{{WorkerMs: 100}, {WorkerMs: 100}, {WorkerMs: 100}, {WorkerMs: 100}}
	cases := []struct {
		name    string
		wall    int64
		mods    []reportModule
		workers int
		want    int64
	}{
		{"parallel", 500, mods, 4, 400},
		{"serial", 500, mods, 1, 100},
		{"the longest file bounds the phase", 1000, []reportModule{{WorkerMs: 700}, {WorkerMs: 10}}, 8, 300},
		{"never negative", 50, mods, 1, 0},
		{"no maxWorkers: not one worker", 1000, []reportModule{{WorkerMs: 600}, {WorkerMs: 600}}, 0, 400},
		{"tsc ran: unknown", 500, []reportModule{{WorkerMs: 1, Typecheck: true}}, 1, 0},
		{"no modules", 500, nil, 1, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := runStartupMs(c.wall, c.mods, c.workers); got != c.want {
				t.Fatalf("startup %d, want %d", got, c.want)
			}
		})
	}
}

var savedLine = regexp.MustCompile(`saved ([0-9.]+)s`)

func claimedSeconds(t *testing.T, out string) float64 {
	t.Helper()
	m := savedLine.FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("no saved time in:\n%s", out)
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func timePlainVitest(t *testing.T, projDir string) float64 {
	t.Helper()
	info, err := InspectProject(projDir, ParsedArgs{})
	if err != nil {
		t.Fatal(err)
	}
	best := 0.0
	for range 2 {
		cmd := exec.Command(info.VitestBin, "run")
		cmd.Dir = projDir
		// A tc installed on this machine must not wrap the run being timed.
		cmd.Env = append(os.Environ(), "TC_DISABLE=1", "NODE_OPTIONS=")
		start := time.Now()
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("plain vitest: %v\n%s", err, out)
		}
		if s := time.Since(start).Seconds(); best == 0 || s < best {
			best = s
		}
	}
	return best
}

// eightFiles replaces the fixture's tests with eight files that each take about delayMs.
func eightFiles(t *testing.T, delayMs int) (projDir string, rels []string) {
	t.Helper()
	projDir, _ = setupFixtureCopy(t)
	for _, name := range []string{"a.test.ts", "b.test.ts"} {
		removeProjectFile(t, projDir, filepath.Join("tests", name))
	}
	for i := range 8 {
		rel := fmt.Sprintf("tests/s%d.test.ts", i)
		writeProjectFile(t, projDir, rel, fmt.Sprintf(`import { expect, it } from 'vitest';
it('waits', async () => {
  await new Promise((done) => setTimeout(done, %d));
  expect(%d).toBeGreaterThanOrEqual(0);
});
`, delayMs, i))
		rels = append(rels, rel)
	}
	return projDir, rels
}

func TestVitestSavedTimeOfFilesStoredOneByOne(t *testing.T) {
	projDir, rels := eightFiles(t, 0)
	for _, rel := range rels {
		assertVitestSummary(t, projDir, "tc: 1 file, 0 cached, 1 run", rel)
	}
	claimed := claimedSeconds(t, assertVitestSummary(t, projDir, "tc: 8 files, 8 cached, 0 run", string(tcFlagNoRevalidate)))
	plain := timePlainVitest(t, projDir)
	t.Logf("claimed %.3fs, plain vitest %.3fs", claimed, plain)
	if claimed > plain*1.35 {
		t.Fatalf("claimed %.3fs, plain vitest takes %.3fs", claimed, plain)
	}
}

func TestVitestSavedTimeOfASuiteStoredInOneRun(t *testing.T) {
	projDir, _ := eightFiles(t, 400)
	code, cold := runTraced(t, runner.RunOptions{WorkDir: projDir, NoRevalidate: true})
	if code != 0 || cold.Files.Run != 8 {
		t.Fatalf("cold run: code=%d files=%+v", code, cold.Files)
	}
	claimed := claimedSeconds(t, assertVitestSummary(t, projDir, "tc: 8 files, 8 cached, 0 run", string(tcFlagNoRevalidate)))
	// Against the run that stored the entries: a second timing would measure the load instead.
	recorded := float64(cold.PhasesMs.Run) / 1000
	t.Logf("claimed %.3fs, the storing run took %.3fs", claimed, recorded)
	if claimed > recorded*1.05 || claimed < recorded*0.5 {
		t.Fatalf("claimed %.3fs, the storing run took %.3fs", claimed, recorded)
	}
}
