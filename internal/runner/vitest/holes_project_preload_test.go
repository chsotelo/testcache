package vitest

import (
	"fmt"
	"testing"
)

// Code of a project that runs before the setup file is only seen by tc's preload, which must
// reach the workers wherever Vitest creates the pool from (the root config on Vitest 3).
func TestVitestProjectCodeBeforeSetupIsObserved(t *testing.T) {
	runnerImport, snapshotImport := "import { VitestTestRunner as Base } from 'vitest/runners';", "vitest/snapshot"
	if fixtureDirName() == "fixture-vitest5" {
		runnerImport, snapshotImport = "import { TestRunner as Base } from 'vitest';", "vitest/runtime"
	}
	const read = "import fs from 'node:fs';\nglobalThis.tcValue = fs.readFileSync(new URL('./value.txt', import.meta.url), 'utf8').trim();\n"
	cases := []struct{ name, option, file, source string }{
		{name: "environment", option: "environment: './env.mjs'", file: "env.mjs",
			source: read + "export default { name: 'custom', transformMode: 'ssr', viteEnvironment: 'ssr', setup() { return { teardown() {} }; } };\n"},
		{name: "runner", option: "runner: './runner.mjs'", file: "runner.mjs",
			source: read + runnerImport + "\nexport default class extends Base {}\n"},
		{name: "snapshot environment", option: "snapshotEnvironment: './snap.mjs'", file: "snap.mjs",
			source: read + fmt.Sprintf("import { VitestSnapshotEnvironment as Base } from '%s';\nexport default new Base();\n", snapshotImport)},
		{name: "parallel setup", option: "sequence: { setupFiles: 'parallel' }, setupFiles: ['./setup.mjs']", file: "setup.mjs", source: read},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			projDir := setupFullFixtureCopy(t)
			writeProjectFile(t, projDir, "vitest.config.ts", "export default { test: { projects: [{ test: { name: 'p', include: ['tests/pre.test.ts'], "+c.option+" } }] } };\n")
			writeProjectFile(t, projDir, c.file, c.source)
			writeProjectFile(t, projDir, "value.txt", "v1\n")
			const target = "tests/pre.test.ts"
			writeProjectFile(t, projDir, target, "import { expect, it } from 'vitest';\nit('sees the value', () => { expect((globalThis as any).tcValue).toBe('v1'); });\n")
			code, out, _ := runVitestFixture(t, projDir, false, target)
			if code != 0 {
				t.Fatalf("first run failed:\n%s", out)
			}
			assertRunOutcome(t, projDir, target, runExpectation{summarySubstr: summaryOneHit})

			writeProjectFile(t, projDir, "value.txt", "v2\n")
			assertRunOutcome(t, projDir, target, runExpectation{summarySubstr: summaryOneRun, wantFailure: true})
		})
	}
}
