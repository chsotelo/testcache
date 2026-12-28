package vitest

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A worker hook module left out of the bundle would be loaded again from its own file, as a
// second instance beside the bundled one.
func TestWorkerBundleHoldsEveryModuleItLoads(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	dir := t.TempDir()
	if _, err := materializeAssets(dir); err != nil {
		t.Fatal(err)
	}
	script := `const hooks = require(process.argv[1]);
if (typeof hooks !== 'function') throw new Error('no entry');
hooks.preload();
const path = require('node:path');
process.stdout.write(Object.keys(require.cache).map((file) => path.basename(file)).join('\\n'));`
	cmd := exec.Command(node, "-e", script, filepath.Join(dir, workerBundle))
	cmd.Env = append(os.Environ(), "NODE_OPTIONS=", "TESTCACHE_COVERAGE_DIR="+t.TempDir())
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("node: %v", err)
	}
	if loaded := strings.Fields(string(out)); !slices.Equal(loaded, []string{workerBundle}) {
		t.Errorf("loaded %q, want the bundle alone; add the others to workerParts", loaded)
	}
}
