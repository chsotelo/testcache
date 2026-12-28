package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var shellStartupFiles = []string{".zshenv", ".bashrc", ".bash_profile", ".bash_login", ".profile"}

func (s scriptHome) rc(name string) string { return filepath.Join(s.home, name) }

func (s scriptHome) assertAbsent(t *testing.T, names ...string) {
	t.Helper()
	for _, name := range names {
		if _, err := os.Lstat(s.rc(name)); !os.IsNotExist(err) {
			t.Fatalf("%s must not exist: %v", name, err)
		}
	}
}

func (s scriptHome) uninstall(t *testing.T) {
	t.Helper()
	out, err := s.run(s.prefix, filepath.Join(s.prefix, "lib", "testcache", "uninstall.sh"))
	if err != nil {
		t.Fatalf("uninstall: %v\n%s", err, out)
	}
}

// shellOutput runs a shell with the test HOME and returns what it prints.
func (s scriptHome) shellOutput(t *testing.T, shell string, args ...string) string {
	t.Helper()
	cmd := exec.Command(shell, args...)
	cmd.Env = s.env(s.prefix)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", shell, args, err, out)
	}
	return string(out)
}

func TestFreshInstallActivatesNothing(t *testing.T) {
	s := newScriptHome(t)
	out := s.install(t)
	s.assertAbsent(t, append([]string{".npmrc"}, shellStartupFiles...)...)
	if !strings.Contains(out, "Not activated") || !strings.Contains(out, "--global") {
		t.Fatalf("the output must say how to activate:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(s.prefix, "bin", "tc")); err != nil {
		t.Fatal(err)
	}
}

func TestUpgradeKeepsTheActivation(t *testing.T) {
	s := newScriptHome(t)
	s.install(t, "--global")
	full := readFile(t, s.rc(".zshenv"))
	npmrc := readFile(t, s.rc(".npmrc"))
	out := s.install(t)
	if readFile(t, s.rc(".zshenv")) != full || readFile(t, s.rc(".npmrc")) != npmrc || !strings.Contains(out, "Active:") {
		t.Fatalf("an upgrade must keep the activation:\n%s", out)
	}

	s.install(t, "--no-node-preload")
	shellOnly := readFile(t, s.rc(".zshenv"))
	if strings.Contains(shellOnly, "NODE_OPTIONS") || !strings.Contains(shellOnly, "pnpm_config_script_shell") {
		t.Fatalf("--no-node-preload:\n%s", shellOnly)
	}
	s.install(t)
	if got := readFile(t, s.rc(".zshenv")); got != shellOnly {
		t.Fatalf("an upgrade must not turn the preload on:\n%s", got)
	}
}

// An upgrade run where node is not on PATH cannot check the preload: it must stay on.
func TestUpgradeWithoutNodeKeepsThePreload(t *testing.T) {
	s := newScriptHome(t)
	s.install(t, "--global")
	before := readFile(t, s.rc(".zshenv"))
	s.noNode = true
	out := s.install(t)
	if got := readFile(t, s.rc(".zshenv")); got != before || !strings.Contains(before, "NODE_OPTIONS") {
		t.Fatalf("the preload was turned off:\n%s\n%s", got, out)
	}
}

// Only the npm entry, written quoted: the upgrade keeps it and adds no shell block.
func TestUpgradeKeepsAQuotedNpmrcEntry(t *testing.T) {
	for _, quote := range []string{`"`, `'`} {
		s := newScriptHome(t)
		line := "script-shell=" + quote + filepath.Join(s.prefix, "bin", shellShimName) + quote + "\n"
		writeFile(t, s.rc(".npmrc"), line, 0o600)
		out := s.install(t)
		s.assertAbsent(t, shellStartupFiles...)
		if readFile(t, s.rc(".npmrc")) != line || !strings.Contains(out, "Active") || strings.Contains(out, "Skipped npm") {
			t.Fatalf("%s: %s\n%s", quote, readFile(t, s.rc(".npmrc")), out)
		}
		s.uninstall(t)
		if strings.Contains(readFile(t, s.rc(".npmrc")), "script-shell") {
			t.Fatalf("%s: uninstall must remove the quoted entry", quote)
		}
	}
}

func TestNoIntegrationsChangesNothing(t *testing.T) {
	s := newScriptHome(t)
	s.install(t, "--global")
	writeFile(t, s.rc(".npmrc"), "", 0o600)
	before := readFile(t, s.rc(".zshenv"))
	s.install(t, "--no-integrations")
	if readFile(t, s.rc(".zshenv")) != before || readFile(t, s.rc(".npmrc")) != "" {
		t.Fatal("--no-integrations must not edit any file")
	}
}

// Characters the shell would expand in a prefix reach the rc file as text.
func TestInstallQuotesThePrefix(t *testing.T) {
	for name, dir := range map[string]string{
		"no blank": "p$(touch${IFS}pwned1)`touch${IFS}pwned2`'q",
		"blanks":   "p $(touch pwned1) `touch pwned2` \"q' $HOME",
	} {
		t.Run(name, func(t *testing.T) {
			s := newScriptHome(t)
			s.prefix = filepath.Join(filepath.Dir(s.prefix), dir)
			out := s.install(t, "--global")
			script := fmt.Sprintf("cd %q && . %q && printf '%%s\\n' \"$pnpm_config_script_shell\" \"${TC_NODE_PRELOAD:-none}\" \"$PATH\"", s.home, s.rc(".zshenv"))
			lines := strings.Split(s.shellOutput(t, "/bin/sh", "-c", script), "\n")
			for _, marker := range []string{"pwned1", "pwned2"} {
				s.assertAbsent(t, marker)
			}
			if want := filepath.Join(s.prefix, "bin", shellShimName); lines[0] != want {
				t.Fatalf("script shell = %q, want %q\n%s", lines[0], want, out)
			}
			preload := filepath.Join(s.prefix, "lib", "testcache", "node-preload.cjs")
			if name == "blanks" {
				preload = "none"
				if !strings.Contains(out, "NODE_OPTIONS cannot carry") {
					t.Fatalf("the refusal must be explained:\n%s", out)
				}
			}
			if lines[1] != preload || !strings.HasPrefix(lines[2], filepath.Join(s.prefix, "bin")+":") {
				t.Fatalf("preload %q, PATH %q\n%s", lines[1], lines[2], out)
			}
			s.uninstall(t)
		})
	}
}

func TestInstallRefusesWhatNpmrcCannotCarry(t *testing.T) {
	s := newScriptHome(t)
	s.prefix = filepath.Join(filepath.Dir(s.prefix), "p${HOME}")
	out := s.install(t, "--global")
	s.assertAbsent(t, ".npmrc")
	if !strings.Contains(out, ".npmrc cannot carry") {
		t.Fatalf("the refusal must be explained:\n%s", out)
	}
}

// A bash login shell reads the first of its login files, not ~/.bashrc.
func TestBashLoginShellIsActivated(t *testing.T) {
	sourcesBashrc := "[ -f ~/.bashrc ] && . ~/.bashrc\n"
	cases := map[string]struct {
		files     map[string]string
		loginFile string
	}{
		"no login file":                 {nil, ".profile"},
		"a profile":                     {map[string]string{".profile": userRCLine + "\n"}, ".profile"},
		"a profile that sources bashrc": {map[string]string{".profile": sourcesBashrc}, ".profile"},
		"a bash_profile":                {map[string]string{".bash_profile": sourcesBashrc, ".profile": userRCLine + "\n"}, ".bash_profile"},
		"a bash_login":                  {map[string]string{".bash_login": userRCLine + "\n"}, ".bash_login"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			s := newScriptHome(t)
			for file, content := range tc.files {
				writeFile(t, s.rc(file), content, 0o644)
			}
			s.install(t, "--global")
			s.install(t)
			for _, file := range []string{".bash_profile", ".bash_login", ".profile"} {
				data, _ := os.ReadFile(s.rc(file))
				if got := strings.Count(string(data), rcBegin); got != map[bool]int{true: 1}[file == tc.loginFile] {
					t.Fatalf("%s has %d blocks", file, got)
				}
				if _, had := tc.files[file]; !had && file != tc.loginFile {
					s.assertAbsent(t, file)
				}
			}
			options := s.shellOutput(t, "bash", "-l", "-c", "printf %s \"$NODE_OPTIONS\"")
			if strings.Count(options, "--require") != 1 {
				t.Fatalf("NODE_OPTIONS = %q", options)
			}
			s.uninstall(t)
			for _, file := range shellStartupFiles {
				if data, _ := os.ReadFile(s.rc(file)); strings.Contains(string(data), rcBegin) {
					t.Fatalf("uninstall left a block in %s", file)
				}
			}
		})
	}
}

func TestZshInstallLeavesBashFilesAlone(t *testing.T) {
	s := newScriptHome(t)
	s.shell = "/bin/zsh"
	s.install(t, "--global")
	s.assertAbsent(t, ".bashrc", ".bash_profile", ".bash_login", ".profile")
}
