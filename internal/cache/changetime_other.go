//go:build !darwin && !linux

package cache

import (
	"os"
	"time"
)

// ChangeTime is unknown on this system: callers must treat the zero time as "may have
// changed".
func ChangeTime(os.FileInfo) time.Time { return time.Time{} }

func inode(os.FileInfo) uint64 { return 0 }
