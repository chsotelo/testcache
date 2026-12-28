package vitest

import "syscall"

// keepsFineChangeTimes reports whether path is on a filesystem known to keep change times in
// nanoseconds that only this machine writes: APFS.
func keepsFineChangeTimes(path string) bool {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return false
	}
	name := make([]byte, 0, len(st.Fstypename))
	for _, c := range st.Fstypename {
		if c == 0 {
			break
		}
		name = append(name, byte(c))
	}
	return string(name) == "apfs"
}
