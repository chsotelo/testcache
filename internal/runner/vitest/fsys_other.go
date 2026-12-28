//go:build !darwin && !linux

package vitest

// keepsFineChangeTimes is false on systems tc knows nothing about.
func keepsFineChangeTimes(string) bool { return false }
