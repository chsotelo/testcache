package vitest

import "time"

// testBuildFlags builds the tc binaries of end-to-end tests with the margin of the run
// window at zero (see freshInputMarginOverride).
const testBuildFlags = "-ldflags=-X github.com/chsotelo/testcache/internal/runner/vitest.freshInputMarginOverride=0s"

// Fixtures are written just before the run, and their change time cannot be backdated. With
// no margin, only what changes after the run started is refused; the tests of the margin
// itself set it back.
func init() { freshInputMargin = time.Duration(0) }
