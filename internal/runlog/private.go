package runlog

import (
	"os"
	"path/filepath"
)

// The run log names directories, arguments and errors of the user's projects: only the user
// reads it.
const (
	privateDirMode  os.FileMode = 0o700
	privateFileMode os.FileMode = 0o600
)

// ensurePrivateDir creates the log directory and closes it to other users, one made by an
// older tc included.
func (l Log) ensurePrivateDir() error {
	if err := os.MkdirAll(l.Dir, privateDirMode); err != nil {
		return err
	}
	tightenMode(l.Dir, privateDirMode)
	return nil
}

// tightenFiles closes the files of the log that an older tc left readable by everyone.
func (l Log) tightenFiles() {
	names := []string{FileName, lockFileName, alertErrorFile}
	for n := 1; n <= rotatedFiles; n++ {
		names = append(names, filepath.Base(l.rotatedPath(n)))
	}
	for _, name := range names {
		tightenMode(filepath.Join(l.Dir, name), privateFileMode)
	}
}

// tightenMode removes the group and other permissions of path. A failure (another owner, a
// missing file) is left as it is: the log must never break a run.
func tightenMode(path string, mode os.FileMode) {
	if info, err := os.Stat(path); err == nil && info.Mode().Perm()&^mode != 0 {
		_ = os.Chmod(path, info.Mode().Perm()&mode)
	}
}
