package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	envNpmUserConfig = "npm_config_userconfig"
	envHome          = "HOME"
	npmrcShellKey    = "script-shell"
	pnpmManagers     = "pnpm 11+"
	npmManagers      = "npm and pnpm 9/10"
)

// configuredShell is a script shell some package manager is told to use.
type configuredShell struct {
	// managers are the package managers that read this setting.
	managers, path string
}

// checkScriptShell covers `pnpm test` / `npm test`. A configured shell that does not exist
// breaks every package script; another existing shell is the user's choice, and only means
// tc does not serve those scripts.
func checkScriptShell(scene doctorScene) doctorCheck {
	const name = "script shell"
	shells := readConfiguredShells(scene)
	if len(shells) == 0 {
		if readActivation(scene.getenv).block {
			return doctorCheck{doctorWarn, name, notActiveInShell}
		}
		return doctorCheck{doctorOK, name, notActivated}
	}
	var inactive, active []string
	for _, s := range shells {
		switch {
		case !shellExists(s.path):
			return doctorCheck{doctorFail, name, fmt.Sprintf("%s is configured for %s but missing: every package script fails; %s", s.path, s.managers, rerunInstaller)}
		case filepath.Base(s.path) != shellShimName:
			inactive = append(inactive, fmt.Sprintf("tc is not active for %s: their script shell is %s", s.managers, s.path))
		default:
			active = append(active, s.path)
		}
	}
	if len(inactive) > 0 {
		return doctorCheck{doctorWarn, name, strings.Join(inactive, "; ")}
	}
	if scene.getenv(envScriptShellPnpmRT) == "" && scene.getenv(envScriptShellNpmRT) == "" {
		return doctorCheck{doctorWarn, name, fmt.Sprintf("%s for %s; %s for %s", active[0], npmManagers, notActiveInShell, pnpmManagers)}
	}
	return doctorCheck{doctorOK, name, active[0]}
}

// readConfiguredShells lists the script shells set in the environment and, for npm, in the
// user's .npmrc, which the environment overrides.
func readConfiguredShells(scene doctorScene) []configuredShell {
	var out []configuredShell
	if path := scene.getenv(envScriptShellPnpmRT); path != "" {
		out = append(out, configuredShell{pnpmManagers, path})
	}
	path := scene.getenv(envScriptShellNpmRT)
	if path == "" {
		path = readNpmrcShell(scene.getenv)
	}
	if path != "" {
		out = append(out, configuredShell{npmManagers, path})
	}
	return out
}

func readNpmrcShell(getenv func(string) string) string {
	file := getenv(envNpmUserConfig)
	home := getenv(envHome)
	if file == "" {
		if home == "" {
			return ""
		}
		file = filepath.Join(home, ".npmrc")
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	shell := ""
	for line := range strings.SplitSeq(string(data), "\n") {
		key, value, found := strings.Cut(line, "=")
		if found && strings.TrimSpace(key) == npmrcShellKey {
			shell = unquoteNpmrc(strings.TrimSpace(value))
		}
	}
	// npm expands ${NAME} and a leading ~/ in the values of a config file.
	shell = os.Expand(shell, getenv)
	if rest, ok := strings.CutPrefix(shell, "~/"); ok {
		return filepath.Join(home, rest)
	}
	return shell
}

// shellExists resolves a bare name such as "bash" on PATH, as the package manager does.
func shellExists(path string) bool {
	if !strings.Contains(path, "/") {
		_, err := exec.LookPath(path)
		return err == nil
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
