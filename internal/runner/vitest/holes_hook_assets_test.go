package vitest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Calls a project can make that no fixture test reaches: a native addon cannot be built here,
// and a pure write must not be taken for a read.
func TestFsHooksRecordAddonsAndOnlyReadingOpens(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	hooks, err := filepath.Abs(filepath.Join("assets", "hooks-fs.cjs"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	script := `const fs = require('node:fs');
const seen = [];
require(process.argv[1]).installFsHooks((kind, p) => seen.push(kind + ' ' + require('node:path').basename(String(p))));
fs.closeSync(fs.openSync('written', 'w'));
fs.closeSync(fs.openSync('truncated', fs.constants.O_RDWR | fs.constants.O_CREAT | fs.constants.O_TRUNC));
fs.closeSync(fs.openSync('written', fs.constants.O_RDONLY));
fs.appendFileSync('appended', 'x');
try { process.dlopen({ exports: {} }, require('node:path').resolve('addon.node')); } catch {}
process.stdout.write(seen.join('\n'));`
	cmd := exec.Command(node, "-e", script, hooks)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "NODE_OPTIONS=")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("node: %v", err)
	}
	got := strings.Split(string(out), "\n")
	if want := []string{"read written", "read addon.node"}; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("recorded %q, want %q", got, want)
	}
}
