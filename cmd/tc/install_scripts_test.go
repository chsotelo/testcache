package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	rcBegin    = "# >>> testcache (tc) >>>"
	rcEnd      = "# <<< testcache (tc) <<<"
	userRCLine = "export KEEP_ME=1"
)

// scriptHome is a throwaway HOME with a release layout (bin/tc and scripts/) to install from.
type scriptHome struct {
	home, release, prefix string
	shell                 string
	noNode                bool
}

func newScriptHome(t *testing.T) scriptHome {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := scriptHome{home: filepath.Join(root, "home"), release: filepath.Join(root, "release"), prefix: filepath.Join(root, "prefix"), shell: "/bin/bash"}
	binary, err := os.ReadFile(buildTC(t).tc)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(s.release, "bin", "tc"), string(binary), 0o755)
	for _, name := range []string{"install.sh", "uninstall.sh", "rcblock.sh"} {
		data, err := os.ReadFile(filepath.Join("..", "..", "scripts", name))
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(s.release, "scripts", name), string(data), 0o755)
	}
	// An npm that only knows the calls the scripts make, so nothing outside HOME is read.
	writeFile(t, filepath.Join(s.home, "tools", "npm"), `#!/bin/sh
rc="$HOME/.npmrc"
case "$1 $2" in
  "config get") echo "$rc" ;;
  "config set") printf '%s=%s\n' "$3" "$4" >> "$rc" ;;
  "config delete") grep -v "^$3=" "$rc" > "$rc.new"; mv "$rc.new" "$rc" ;;
esac
`, 0o755)
	return s
}

func (s scriptHome) env(prefixEnv string) []string {
	path := filepath.Join(s.home, "tools") + ":/usr/bin:/bin"
	if node, err := exec.LookPath("node"); err == nil && !s.noNode {
		path += ":" + filepath.Dir(node)
	}
	return []string{"HOME=" + s.home, "PATH=" + path, "SHELL=" + s.shell, "PREFIX=" + prefixEnv}
}

func (s scriptHome) run(prefixEnv, script string, args ...string) (string, error) {
	cmd := exec.Command("bash", append([]string{script}, args...)...)
	cmd.Env = s.env(prefixEnv)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (s scriptHome) install(t *testing.T, args ...string) string {
	t.Helper()
	out, err := s.run(s.prefix, filepath.Join(s.release, "scripts", "install.sh"), args...)
	if err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	return out
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// A custom userconfig still naming tc-shell is found even without npm on PATH.
func TestUninstallSeesACustomUserconfig(t *testing.T) {
	s := newScriptHome(t)
	s.install(t)
	custom := filepath.Join(s.home, "custom-npmrc")
	writeFile(t, custom, "script-shell="+filepath.Join(s.prefix, "bin", "tc-shell")+"\n", 0o600)
	if err := os.Remove(filepath.Join(s.home, "tools", "npm")); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", filepath.Join(s.prefix, "lib", "testcache", "uninstall.sh"))
	s.noNode = true
	cmd.Env = append(s.env(""), "NPM_CONFIG_USERCONFIG="+custom)
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), custom) {
		t.Fatalf("the leftover reference must be reported: %v\n%s", err, out)
	}
}

// A dotfiles setup: ~/.zshenv is a symlink. Install and uninstall edit the file it points to,
// keeping the link, the mode and the user's lines, and the first backup stays.
func TestInstallKeepsSymlinkedRCFiles(t *testing.T) {
	s := newScriptHome(t)
	dotfile := filepath.Join(s.home, "dotfiles", "zshenv")
	writeFile(t, dotfile, userRCLine+"\n", 0o640)
	if err := os.Chmod(dotfile, 0o640); err != nil {
		t.Fatal(err)
	}
	rc := filepath.Join(s.home, ".zshenv")
	if err := os.Symlink(filepath.Join("dotfiles", "zshenv"), rc); err != nil {
		t.Fatal(err)
	}

	s.install(t, "--global")
	first := readFile(t, dotfile)
	writeFile(t, dotfile, first+"export AFTER=1\n", 0o640)
	s.install(t)
	second := readFile(t, dotfile)

	if info, err := os.Lstat(rc); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf(".zshenv must stay a symlink: %v", err)
	}
	assertMode(t, dotfile, 0o640)
	if second != first+"export AFTER=1\n" || strings.Count(second, rcBegin) != 1 {
		t.Fatalf("reinstall must replace the block in place:\n%s", second)
	}
	if backup := readFile(t, rc+".tc-backup"); backup != userRCLine+"\n" {
		t.Fatalf("the backup must stay the pristine file, got %q", backup)
	}

	// The installed copy removes its own prefix, whatever PREFIX says now.
	uninstaller := filepath.Join(s.prefix, "lib", "testcache", "uninstall.sh")
	out, err := s.run("", uninstaller)
	if err != nil {
		t.Fatalf("uninstall: %v\n%s", err, out)
	}
	if got := readFile(t, dotfile); got != userRCLine+"\nexport AFTER=1\n" {
		t.Fatalf("uninstall must leave the user's lines: %q\n%s", got, out)
	}
	if info, err := os.Lstat(rc); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf(".zshenv must stay a symlink: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.prefix, "bin", "tc")); !os.IsNotExist(err) {
		t.Fatalf("the binary of the custom prefix must be removed: %v\n%s", err, out)
	}
	if strings.Contains(readFile(t, filepath.Join(s.home, ".npmrc")), "script-shell") {
		t.Fatalf("the .npmrc entry must be removed\n%s", out)
	}
	// A shell opened before the uninstall still names tc-shell as its script shell.
	cmd := exec.Command(filepath.Join(s.prefix, "bin", shellShimName), "-c", "printf still-works")
	if got, err := cmd.Output(); err != nil || string(got) != "still-works" {
		t.Fatalf("tc-shell must keep working: %q %v", got, err)
	}
	// Installing again brings the real one back.
	s.install(t, "--global")
	if target, err := os.Readlink(filepath.Join(s.prefix, "bin", shellShimName)); err != nil || target != "tc" {
		t.Fatalf("tc-shell must be the link again: %q %v", target, err)
	}
}

func TestInstallStopsOnAMissingEndMarker(t *testing.T) {
	s := newScriptHome(t)
	s.install(t, "--global")
	rc := filepath.Join(s.home, ".zshenv")
	damaged := strings.Replace(readFile(t, rc), rcEnd+"\n", "", 1) + userRCLine + "\n"
	writeFile(t, rc, damaged, 0o644)
	bashrc := readFile(t, filepath.Join(s.home, ".bashrc"))
	uninstaller := filepath.Join(s.prefix, "lib", "testcache", "uninstall.sh")

	for _, script := range []string{filepath.Join(s.release, "scripts", "install.sh"), uninstaller} {
		out, err := s.run(s.prefix, script)
		if err == nil || !strings.Contains(out, "Nothing was changed") {
			t.Fatalf("%s must stop: %v\n%s", script, err, out)
		}
		if readFile(t, rc) != damaged || readFile(t, filepath.Join(s.home, ".bashrc")) != bashrc {
			t.Fatalf("%s changed a file", script)
		}
	}
	if _, err := os.Stat(filepath.Join(s.prefix, "bin", "tc")); err != nil {
		t.Fatal("uninstall must not have removed anything")
	}
}

// The benchmark's baseline must be plain Vitest even in a shell where tc is installed.
func TestBenchBaselineIsPlainVitest(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not installed")
	}
	dir := t.TempDir()
	seen := filepath.Join(dir, "seen")
	writeFile(t, filepath.Join(dir, "pnpm"), "#!/bin/sh\necho \"disable=$TC_DISABLE options=$NODE_OPTIONS\" > '"+seen+"'\n", 0o755)
	writeFile(t, filepath.Join(dir, "tc"), "#!/bin/sh\nexit 0\n", 0o755)
	// A copy of the script, so the temporary build directory it makes lands in dir.
	bench, err := os.ReadFile(filepath.Join("..", "..", "scripts", "bench.sh"))
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "scripts", "bench.sh")
	writeFile(t, script, string(bench), 0o755)
	cmd := exec.Command("bash", script, dir, "x")
	cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "TC_BIN="+filepath.Join(dir, "tc"),
		"TC_DISABLE=", "NODE_OPTIONS=--no-warnings")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("bench: %v\n%s", err, out)
	}
	if got := strings.TrimSpace(readFile(t, seen)); got != "disable=1 options=" {
		t.Fatalf("the baseline ran with %q", got)
	}
}
