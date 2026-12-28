package vitest

import "syscall"

// keepsFineChangeTimes reports whether path is on a local filesystem known to keep change
// times in nanoseconds. Network, FUSE, virtiofs, 9p and unknown types are not. Neither is
// overlayfs: statfs does not tell what holds its layers, and a lower layer may be a FUSE or
// virtiofs mount whose files get their change times from another clock.
func keepsFineChangeTimes(path string) bool {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return false
	}
	// The width of Type differs between architectures; every magic number fits 32 bits.
	switch uint32(st.Type) {
	case 0xEF53, // ext4 (ext2 and ext3 share it; their whole-second times do not pass as fine)
		0x58465342, // xfs
		0x9123683E, // btrfs
		0x01021994, // tmpfs
		0xF2F52010, // f2fs
		0x2FC12FC1: // zfs
		return true
	}
	return false
}
