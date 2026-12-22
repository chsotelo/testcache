package integrate

import "strings"

// shellSafeChars need no quoting anywhere in a command word.
const shellSafeChars = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-./@+,%:"

func isShellSafe(s string) bool {
	return s != "" && strings.Trim(s, shellSafeChars) == ""
}

// quoteShellPath renders an absolute path as one shell word. A path under home is written
// with "~/" only when the rest needs no quoting, so the shell expands it to the same file.
func quoteShellPath(path, home string) string {
	if home != "" && home != "/" {
		if rest, ok := strings.CutPrefix(path, strings.TrimSuffix(home, "/")+"/"); ok && isShellSafe(rest) {
			return "~/" + rest
		}
	}
	if isShellSafe(path) {
		return path
	}
	return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
}
