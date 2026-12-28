package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	envZdotdir = "ZDOTDIR"
	// rcBlockBegin and rcBlockEnd delimit the block scripts/install.sh manages.
	rcBlockBegin = "# >>> testcache (tc) >>>"
	rcBlockEnd   = "# <<< testcache (tc) <<<"
	rcPreloadSet = "export TC_NODE_PRELOAD="
)

// activation is what the installer left on this machine, whatever this shell loaded.
type activation struct {
	// block is a shell rc block, preload one that loads the Node preload, npm a tc script
	// shell in the user .npmrc.
	block, preload, npm bool
}

func readActivation(getenv func(string) string) activation {
	a := activation{npm: filepath.Base(readNpmrcShell(getenv)) == shellShimName}
	home := getenv(envHome)
	if home == "" {
		return a
	}
	zdotdir := getenv(envZdotdir)
	if zdotdir == "" {
		zdotdir = home
	}
	files := []string{filepath.Join(zdotdir, ".zshenv")}
	for _, name := range []string{".bashrc", ".bash_profile", ".bash_login", ".profile"} {
		files = append(files, filepath.Join(home, name))
	}
	for _, file := range files {
		a.readBlock(file)
	}
	return a
}

func (a *activation) readBlock(file string) {
	data, err := os.ReadFile(file)
	if err != nil {
		return
	}
	lines := strings.Split(string(data), "\n")
	start := slices.Index(lines, rcBlockBegin)
	if start < 0 {
		return
	}
	a.block = true
	for _, line := range lines[start:] {
		if line == rcBlockEnd {
			return
		}
		a.preload = a.preload || strings.HasPrefix(line, rcPreloadSet)
	}
}

// unquoteNpmrc reads a value of an npm config file, which may be quoted either way.
func unquoteNpmrc(value string) string {
	if len(value) < 2 || value[0] != value[len(value)-1] || (value[0] != '"' && value[0] != '\'') {
		return value
	}
	var decoded string
	if value[0] == '"' && json.Unmarshal([]byte(value), &decoded) == nil {
		return decoded
	}
	return value[1 : len(value)-1]
}
