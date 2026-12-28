package faults_test

import "testing"

const concurrentRuns = 4

func startMany(p *project, n int) []*running {
	p.t.Helper()
	runs := make([]*running, n)
	for i := range runs {
		runs[i] = p.start(p.tcCmd("vitest", "run"))
	}
	return runs
}

// waitAll checks locks only once every run has ended: until then they are rightly held.
func waitAll(p *project, runs []*running) []result {
	p.t.Helper()
	out := make([]result, len(runs))
	for i, r := range runs {
		out[i] = r.finished()
		if left := r.watched.leftovers(); left != "" {
			p.t.Fatalf("processes left alive:\n%s", left)
		}
	}
	p.checkLocksFree()
	return out
}

func TestConcurrentColdRuns(t *testing.T) {
	p := newProject(t)
	for i, got := range waitAll(p, startMany(p, concurrentRuns)) {
		if got.code != 0 {
			t.Fatalf("concurrent run %d: exit %d\n%s", i, got.code, got.tail())
		}
	}
	p.recovered()
}

func TestConcurrentRunsWhileSourceChanges(t *testing.T) {
	p := newProject(t)
	runs := startMany(p, concurrentRuns-1)
	restore := p.breakSource()
	runs = append(runs, startMany(p, 1)...)
	results := waitAll(p, runs)
	// The late run started after the edit, so it must see it. The others may have read
	// either version.
	if late := results[len(results)-1]; late.code != 1 {
		t.Fatalf("a run started after the edit exited %d\n%s", late.code, late.tail())
	}
	p.same(1, "broken source after concurrent runs")
	restore()
	p.same(0, "restored source")
}
