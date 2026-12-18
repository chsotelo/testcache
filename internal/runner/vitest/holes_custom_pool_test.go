package vitest

import (
	"path/filepath"
	"testing"
)

// A plugin can swap the pool in its own configureVitest, after tc's plugin ran: that is how
// a runtime plugin moves the tests into another runtime. This one keeps the
// forks pool underneath, and its worker lacks the Node API tc's hooks need.
const customPoolConfig = `import { defineConfig } from 'vitest/config';
export default defineConfig({
  plugins: [{
    name: 'swap-pool',
    configureVitest({ project }) {
      project.config.pool = 'edge-pool';
      project.config.poolRunner = {
        name: 'edge-pool',
        createPoolWorker: (options) => new ForksPoolWorker(options),
      };
    },
  }],
  test: { setupFiles: ['./own-setup.ts'] },
});
`

// tc injected its hooks into every pool. In a runtime that is not Node they threw, and a
// suite that passes with plain Vitest failed under tc.
func TestVitestCustomPoolRunsWithoutHooksAndIsNotCached(t *testing.T) {
	if fixtureDirName() == "fixture-vitest3" {
		t.Skip("Vitest 3 takes a custom pool as a module path, not as a pool runner")
	}
	projDir, _ := setupFixtureCopy(t)
	writeFixtureFile(t, filepath.Join(projDir, "vitest.config.ts"),
		"import { ForksPoolWorker } from 'vitest/node';\n"+customPoolConfig)
	writeFixtureFile(t, filepath.Join(projDir, "own-setup.ts"), "globalThis.ownSetupRan = true;\n")
	writeFixtureFile(t, filepath.Join(projDir, "tests", "a.test.ts"), `import fs from 'node:fs';
import { expect, it } from 'vitest';
it('runs with the project setup and without tc hooks', () => {
  expect(globalThis.ownSetupRan).toBe(true);
  expect(String(fs.readFileSync)).not.toContain('tcFsHook');
});
`)
	assertVitestSummary(t, projDir, "tc: 2 files, 0 cached, 2 run")
	assertVitestSummary(t, projDir, "tc: 2 files, 0 cached, 2 run")
	assertExplainContains(t, projDir, "tests/a.test.ts", "custom pool (edge-pool)")
}
