package vitest

import (
	"fmt"
	"testing"
)

func pickedRevalidations(t *testing.T, rate, draw float64, hits, misses int, excluded ...discoveredTarget) (revalidated int, plan executionPlan) {
	t.Helper()
	plan = executionPlan{excluded: excluded}
	for i := range hits {
		plan.hits = append(plan.hits, &targetState{absPath: fmt.Sprintf("/p/h%d.test.ts", i)})
	}
	for i := range misses {
		plan.misses = append(plan.misses, &targetState{absPath: fmt.Sprintf("/p/m%d.test.ts", i)})
	}
	applyRevalidation(&plan, rate, func() float64 { return draw })
	for _, st := range plan.misses {
		if st.revalidating {
			revalidated++
		}
	}
	if len(plan.hits)+len(plan.misses) != hits+misses {
		t.Fatalf("files lost: %d hits, %d misses", len(plan.hits), len(plan.misses))
	}
	return revalidated, plan
}

func TestRevalidationDecidesOncePerFullyCachedRun(t *testing.T) {
	cases := []struct {
		name       string
		rate, draw float64
		hits, want int
	}{
		{"rate zero", 0, 0, 10, 0},
		{"rate one re-runs everything", 1, 0.99, 10, 10},
		{"the run is not picked", 0.02, 0.5, 200, 0},
		{"picked: a share of the files", 0.02, 0.01, 200, 4},
		{"picked: at least one", 0.02, 0, 3, 1},
		{"no float excess", 0.1, 0, 30, 3},
		{"nothing cached", 0.5, 0, 0, 0},
		{"the highest draw picks inside the list", 0.999999, 0.999, 5, 5},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got, _ := pickedRevalidations(t, c.rate, c.draw, c.hits, 0); got != c.want {
				t.Fatalf("revalidated %d files, want %d", got, c.want)
			}
		})
	}
}

func TestRevalidationSamplesEachFileWhenVitestStartsAnyway(t *testing.T) {
	// The draw is under the rate for every file, as with a per-file sample.
	if got, _ := pickedRevalidations(t, 0.02, 0, 10, 1); got != 10 {
		t.Fatalf("with a miss: revalidated %d, want 10", got)
	}
	if got, _ := pickedRevalidations(t, 0.02, 0, 10, 0, discoveredTarget{File: "/p/x.test.ts"}); got != 10 {
		t.Fatalf("with an excluded file: revalidated %d, want 10", got)
	}
}

func TestRevalidationKeepsToWhatARelatedRunSelects(t *testing.T) {
	selected := &targetState{absPath: "/p/a.test.ts"}
	other := &targetState{absPath: "/p/b.test.ts"}
	plan := executionPlan{
		env:     &runEnv{proj: ProjectInfo{RepoRoot: "/p"}},
		hits:    []*targetState{other, selected},
		related: newRelatedSelection("/p", []string{"a.test.ts"}),
	}
	applyRevalidation(&plan, 1, nil)
	if !selected.revalidating || other.revalidating || len(plan.misses) != 1 {
		t.Fatalf("selected=%v other=%v misses=%d", selected.revalidating, other.revalidating, len(plan.misses))
	}
}
