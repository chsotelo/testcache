package cache

import (
	"os"
	"syscall"
	"time"
)

// ChangeTime returns when the file's content or metadata last changed (ctime), which unlike
// the modification time a program cannot set. It is zero when info does not carry it.
func ChangeTime(info os.FileInfo) time.Time {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return time.Time{}
	}
	return time.Unix(st.Ctimespec.Unix())
}

func inode(info os.FileInfo) uint64 {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0
	}
	return st.Ino
}
