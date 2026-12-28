package vitest

import "runtime"

// savedRun is what the estimate of the time saved needs to know about the run.
type savedRun struct {
	// files is how many files plain Vitest would have run.
	files         int
	vitestStarted bool
	// cpus stands in for the workers of an entry that does not say them.
	cpus int
}

// estimateSaved is a conservative estimate, in milliseconds, of what plain Vitest would have
// spent on the replayed files: their worker time spread over the workers, plus one startup
// when Vitest did not start at all. It never exceeds the files' own time.
func estimateSaved(hits []*targetState, run savedRun) int64 {
	var workerSum, oldSum, startup int64
	workers, stored := 0, 0
	for _, st := range hits {
		e := st.hit
		if e.WorkerMs <= 0 {
			// Stored before worker times: its share of a run may include that run's startup.
			oldSum += savedByOldEntry(e.WallShareMs, e.DurationMs)
			continue
		}
		workerSum += e.WorkerMs
		n := e.Workers
		if n <= 0 {
			n = run.cpus
		}
		workers = max(workers, n)
		if stored == 0 || e.StartupMs < startup {
			startup = e.StartupMs
		}
		stored++
	}
	saved := workerSum/int64(parallelism(workers, run.files)) + oldSum
	if !run.vitestStarted {
		saved += startup
	}
	return min(saved, workerSum+oldSum)
}

func savedByOldEntry(wallShareMs, durationMs int64) int64 {
	if wallShareMs > 0 {
		return min(wallShareMs, durationMs)
	}
	return durationMs
}

func parallelism(workers, files int) int {
	return max(1, min(workers, files))
}

// runStartupMs is what a run took besides running its files: its wall time less the least the
// files can have taken. Unknown, and so zero, when tsc ran: its time is in no file's.
func runStartupMs(wallMs int64, mods []reportModule, workers int) int64 {
	// A config that sets no maxWorkers leaves Vitest about one per CPU.
	if workers <= 0 {
		workers = runtime.NumCPU()
	}
	var sum, longest int64
	for _, m := range mods {
		if m.Typecheck {
			return 0
		}
		sum += m.WorkerMs
		longest = max(longest, m.WorkerMs)
	}
	if len(mods) == 0 {
		return 0
	}
	return max(0, wallMs-max(longest, sum/int64(parallelism(workers, len(mods)))))
}
