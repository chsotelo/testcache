//go:build darwin || freebsd || netbsd || openbsd || dragonfly

package vitest

import "syscall"

const ioctlGetTermios = syscall.TIOCGETA
