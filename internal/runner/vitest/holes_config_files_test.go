package vitest

import (
	"os/exec"
	"testing"
)

// runnerSource names a custom runner that only sets a value at its top level: no function of
// it runs, so coverage alone does not make it a dependency. Vitest 5 exports the base class
// from another entry point.
func runnerSource(value string) string {
	base := "import { VitestTestRunner as Base } from 'vitest/runners';\n"
	if fixtureMajor() >= 5 {
		base = "import { TestRunner as Base } from 'vitest';\n"
	}
	return base + "(globalThis as any).fromRunner = '" + value + "';\nexport default Base;\n"
}

func TestVitestConfigNamedFilesAreInputs(t *testing.T) {
	projDir := setupFullFixtureCopy(t)
	writeProjectFile(t, projDir, "vitest.config.ts", "import { defineConfig } from 'vitest/config';\nexport default defineConfig({ test: { runner: './setup/runner.ts' } });\n")
	writeProjectFile(t, projDir, "setup/runner.ts", runnerSource("one"))
	writeProjectFile(t, projDir, "tests/hole-runner.test.ts", "import { expect, it } from 'vitest';\nit('t', () => expect((globalThis as any).fromRunner).toBe('one'));\n")
	assertRunsThenHits(t, projDir, holeTarget("runner"))
	writeProjectFile(t, projDir, "setup/runner.ts", runnerSource("two"))
	assertRunOutcome(t, projDir, holeTarget("runner"), runExpectation{summarySubstr: summaryOneRun, wantFailure: true})
}

// With sequence.hooks "list", tc's own afterAll runs before the file's.
func TestVitestHooksAfterTCsAfterAllAreObserved(t *testing.T) {
	for _, order := range []string{"list", "parallel"} {
		t.Run(order, func(t *testing.T) {
			projDir := setupFullFixtureCopy(t)
			writeProjectFile(t, projDir, "vitest.config.ts", "import { defineConfig } from 'vitest/config';\nexport default defineConfig({ test: { sequence: { hooks: '"+order+"' } } });\n")
			writeProjectFile(t, projDir, "data/after.txt", "v1")
			writeProjectFile(t, projDir, "tests/hole-after.test.ts", "import fs from 'node:fs';\nimport { afterAll, expect, it } from 'vitest';\nafterAll(async () => { await new Promise((r) => setTimeout(r, 50)); expect(fs.readFileSync('data/after.txt', 'utf8')).toBe('v1'); });\nit('t', () => {});\n")
			assertRunsThenHits(t, projDir, holeTarget("after"))
			writeProjectFile(t, projDir, "data/after.txt", "v2")
			assertRunOutcome(t, projDir, holeTarget("after"), runExpectation{summarySubstr: summaryOneRun, wantFailure: true})
		})
	}
}

// What a cleanup calls first, after tc's own hook, is an input; a module the file loads and
// never executes is not, whatever the order of the hooks.
func TestVitestLateCleanupsAreFollowedExactly(t *testing.T) {
	for _, order := range []string{"stack", "list", "parallel"} {
		t.Run(order, func(t *testing.T) {
			projDir := setupFullFixtureCopy(t)
			module := func(name, value string) {
				writeProjectFile(t, projDir, "src/"+name+".ts", "export function "+name+"() { return '"+value+"'; }\n")
			}
			writeProjectFile(t, projDir, "vitest.config.ts", "import { defineConfig } from 'vitest/config';\nexport default defineConfig({ test: { sequence: { hooks: '"+order+"' } } });\n")
			module("holeLate", "v1")
			module("holeIdle", "v1")
			writeProjectFile(t, projDir, "tests/hole-late.test.ts", "import { beforeAll, expect, it } from 'vitest';\nimport { holeLate } from '../src/holeLate';\nimport { holeIdle } from '../src/holeIdle';\nexport const idle = () => holeIdle();\nbeforeAll(() => async () => { await new Promise((r) => setTimeout(r, 50)); expect(holeLate()).toBe('v1'); });\nit('t', () => {});\n")
			assertRunsThenHits(t, projDir, holeTarget("late"))
			module("holeIdle", "v2")
			assertRunOutcome(t, projDir, holeTarget("late"), runExpectation{summarySubstr: summaryOneHit})
			module("holeLate", "v2")
			assertRunOutcome(t, projDir, holeTarget("late"), runExpectation{summarySubstr: summaryOneRun, wantFailure: true})
		})
	}
}

func TestVitestSQLiteDatabaseIsAnInput(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	projDir := setupFullFixtureCopy(t)
	database := func(value string) {
		t.Helper()
		cmd := exec.Command(node, "-e", "const { DatabaseSync } = require('node:sqlite'); const db = new DatabaseSync('data/app.db'); db.exec(\"create table if not exists t(v text); delete from t; insert into t values ('"+value+"')\"); db.close();")
		cmd.Dir = projDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Skipf("node:sqlite is unavailable: %v %s", err, out)
		}
		ageFixtureTree(t, projDir)
	}
	database("v1")
	writeProjectFile(t, projDir, "tests/hole-sqlite.test.ts", "import { createRequire } from 'node:module';\nimport { expect, it } from 'vitest';\nconst { DatabaseSync } = createRequire(import.meta.url)('node:sqlite');\nit('t', () => expect(new DatabaseSync('data/app.db', { readOnly: true }).prepare('select v from t').get().v).toBe('v1'));\n")
	assertRunsThenHits(t, projDir, holeTarget("sqlite"))
	database("v2")
	assertRunOutcome(t, projDir, holeTarget("sqlite"), runExpectation{summarySubstr: summaryOneRun, wantFailure: true})
}
