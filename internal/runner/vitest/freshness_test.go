package vitest

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chsotelo/testcache/internal/cache"
	"github.com/chsotelo/testcache/internal/runner"
)

func TestJudgeChange(t *testing.T) {
	start := time.Unix(1_000_000, 500_000_000)
	const base = 2 * time.Second
	// fine is a change time ago before start whose sub-second part no coarse clock produces.
	fine := func(ago time.Duration) time.Time { return start.Add(-ago).Truncate(time.Second).Add(123_456_789) }
	at := func(ago time.Duration) time.Time { return start.Add(-ago) }
	const step = time.Second + 376_543_211 // start-step ends in .123456789
	cases := []struct {
		name    string
		changed time.Time
		fineFS  bool
		stepped bool
		base    time.Duration
		recent  bool
		margin  time.Duration
	}{
		{"rested", at(3 * time.Second), false, false, base, false, base},
		{"saved a second ago", at(step), true, false, base, false, fineInputMargin},
		{"saved a second ago, unknown filesystem", at(step), false, false, base, true, base},
		{"saved a second ago, the clock stepped", at(step), true, true, base, true, base},
		{"whole seconds", at(1500 * time.Millisecond), true, false, base, true, base},
		{"multiple of 10ms", at(1230 * time.Millisecond), true, false, base, true, base},
		{"just saved", at(100*time.Millisecond + 1), true, false, base, true, fineInputMargin},
		{"during the run", start.Add(1234567), true, false, base, true, fineInputMargin},
		{"in the future", start.Add(time.Hour + 1234567), true, false, base, true, fineInputMargin},
		{"unknown change time", time.Time{}, true, false, base, true, base},
		{"test hook: no margin", fine(0).Add(-time.Second), true, false, 0, false, 0},
		{"a smaller base is kept", at(120*time.Millisecond + 1), true, false, 100 * time.Millisecond, false, 100 * time.Millisecond},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			facts := changeFacts{changed: c.changed, start: start, fineFS: func() bool { return c.fineFS }, clockStepped: c.stepped}
			recent, margin := judgeChange(facts, c.base)
			if recent != c.recent || margin != c.margin {
				t.Fatalf("recent=%v margin=%v, want %v %v", recent, margin, c.recent, c.margin)
			}
		})
	}
}

func TestClockStepped(t *testing.T) {
	for _, c := range []struct {
		wall, mono time.Duration
		want       bool
	}{
		{time.Second, time.Second, false},
		{time.Second + 40*time.Millisecond, time.Second, false},
		{time.Second - 60*time.Millisecond, time.Second, true},
		{time.Second + 60*time.Millisecond, time.Second, true},
		{-time.Hour, time.Second, true},
	} {
		if got := clockStepped(c.wall, c.mono); got != c.want {
			t.Errorf("clockStepped(%v, %v) = %v", c.wall, c.mono, got)
		}
	}
}

// releaseMargin puts back the margin a release build has.
func releaseMargin(t *testing.T) {
	t.Helper()
	saved := freshInputMargin
	freshInputMargin = 2 * time.Second
	t.Cleanup(func() { freshInputMargin = saved })
}

func TestRunWindowMessageNamesTheMargin(t *testing.T) {
	releaseMargin(t)
	env, root := unitEnv(t)
	writeProjectFile(t, root, "dep.ts", "one")
	reason := openRunWindow(env, nil).rejectFile(env, inputDep, cache.DepHash{Path: "dep.ts", Hash: "sha256:x"})
	want := "less than 2s before"
	if keepsFineChangeTimes(filepath.Join(root, "dep.ts")) {
		want = "less than 150ms before"
	}
	// A change time that happens to be round keeps the long margin.
	if !strings.Contains(reason, want) && !strings.Contains(reason, "less than 2s before") {
		t.Fatalf("reason = %q, want %q", reason, want)
	}
}

// The daily case: save, look at the file, run. The pass is stored.
func TestVitestFileSavedJustBeforeTheRunIsCached(t *testing.T) {
	releaseMargin(t)
	projDir, _ := setupFixtureCopy(t)
	if !keepsFineChangeTimes(filepath.Join(projDir, "src", "usedByA.ts")) {
		t.Skip("this filesystem is not known to keep fine change times")
	}
	time.Sleep(300 * time.Millisecond)
	writeFixtureFile(t, filepath.Join(projDir, "src", "usedByA.ts"),
		readProjectFile(t, projDir, "src/usedByA.ts")+"\n// saved\nexport const saved = 1;\n")
	time.Sleep(300 * time.Millisecond)
	for _, want := range []string{summaryTwoRuns, summaryTwoHits} {
		code, out, errOut := runVitestWithOpts(t, runner.RunOptions{WorkDir: projDir, NoRevalidate: true})
		if code != 0 || !strings.Contains(out, want) {
			t.Fatalf("code=%d want %q\n%s%s", code, want, out, errOut)
		}
	}
}
