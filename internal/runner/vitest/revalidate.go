package vitest

import "math"

// applyRevalidation moves to the misses the cached files this run executes again. When
// Vitest starts anyway, each file is sampled on its own. A run served wholly from the cache
// decides once whether to start it, so the chance does not grow with the size of the suite,
// and then re-runs the same share of the files.
func applyRevalidation(plan *executionPlan, rate float64, randFn func() float64) {
	if rate <= 0 || len(plan.hits) == 0 {
		return
	}
	var picked map[*targetState]bool
	if len(plan.misses)+len(plan.excluded) > 0 {
		picked = sampleEach(plan.hits, rate, randFn)
	} else {
		candidates := plan.hits
		// A file the related run does not select must not start Vitest.
		if plan.related != nil {
			candidates = plan.related.filter(plan.env.proj.RepoRoot, candidates)
		}
		picked = sampleRun(candidates, rate, randFn)
	}
	kept := make([]*targetState, 0, len(plan.hits))
	for _, st := range plan.hits {
		if picked[st] {
			st.revalidating = true
			plan.misses = append(plan.misses, st)
			continue
		}
		kept = append(kept, st)
	}
	plan.hits = kept
}

func sampleEach(hits []*targetState, rate float64, randFn func() float64) map[*targetState]bool {
	picked := make(map[*targetState]bool)
	for _, st := range hits {
		if shouldRevalidate(rate, randFn) {
			picked[st] = true
		}
	}
	return picked
}

func sampleRun(hits []*targetState, rate float64, randFn func() float64) map[*targetState]bool {
	if len(hits) == 0 || !shouldRevalidate(rate, randFn) {
		return nil
	}
	left := append([]*targetState(nil), hits...)
	picked := make(map[*targetState]bool)
	for range revalidationCount(rate, len(hits)) {
		i := randomIndex(len(left), randFn)
		picked[left[i]] = true
		left[i] = left[len(left)-1]
		left = left[:len(left)-1]
	}
	return picked
}

// revalidationCount is ceil(rate*n), at least 1 and at most n.
func revalidationCount(rate float64, n int) int {
	// The tolerance keeps 0.1*30 from counting as more than 3.
	count := int(math.Ceil(rate*float64(n) - 1e-9))
	return max(1, min(count, n))
}

func randomIndex(n int, randFn func() float64) int {
	if randFn == nil {
		randFn = func() float64 {
			// Without randomness the first file is as good as any.
			v, _ := cryptoRandFloat64()
			return v
		}
	}
	return max(0, min(int(randFn()*float64(n)), n-1))
}
