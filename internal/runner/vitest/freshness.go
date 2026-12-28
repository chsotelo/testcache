package vitest

import "time"

// fineInputMargin replaces freshInputMargin for a file whose change time is fine grained
// on a local filesystem. Linux stamps files with the coarse clock, so such a time can be up
// to one tick (10 ms) earlier than the write; the margin is far above that.
// Only tests change it.
var fineInputMargin = 150 * time.Millisecond

const (
	// maxClockStep is how far the wall clock may drift from the monotonic one during a run
	// before change times stop being compared this closely with its start.
	maxClockStep = 50 * time.Millisecond
	// coarseStamp: a change time that is a multiple of it shows no sign of a fine clock.
	coarseStamp = 10 * time.Millisecond
)

// changeFacts is what decides whether a file changed too close to the run to be trusted.
type changeFacts struct {
	changed, start time.Time
	// fineFS reports whether the file is on a filesystem known to keep fine change times. It
	// is asked only when the answer matters.
	fineFS       func() bool
	clockStepped bool
}

// judgeChange reports whether the file changed during the run or less than margin before it,
// and the margin that applied. base is the margin for a file nothing more is known about.
func judgeChange(f changeFacts, base time.Duration) (recent bool, margin time.Duration) {
	// Zero means the system does not tell: the file may have changed.
	if f.changed.IsZero() {
		return true, base
	}
	margin = base
	if base > fineInputMargin && !f.clockStepped && fineTimestamp(f.changed) && f.fineFS() {
		margin = fineInputMargin
	}
	return !f.changed.Before(f.start.Add(-margin)), margin
}

func fineTimestamp(t time.Time) bool {
	return time.Duration(t.Nanosecond())%coarseStamp != 0
}

// clockStepped compares how long something took on the wall clock and on the monotonic one.
func clockStepped(wall, monotonic time.Duration) bool {
	return (wall - monotonic).Abs() > maxClockStep
}
