package vitest

import "testing"

// A run that starts only some projects does not see what the globalSetup of the others reads.
// Those inputs must stay, or the files of the others never hit again.
func TestVitestPartialRunKeepsOtherProjectsInputs(t *testing.T) {
	projDir := setupFullFixtureCopy(t)
	writeProjectFile(t, projDir, "vitest.config.ts", `export default { test: { projects: [
  { test: { name: 'p1', include: ['p1/*.test.ts'], globalSetup: './p1/setup.ts' } },
  { test: { name: 'p2', include: ['p2/*.test.ts'] } },
] } };
`)
	writeProjectFile(t, projDir, "p1/v.txt", "v1\n")
	writeProjectFile(t, projDir, "p1/setup.ts", "import fs from 'node:fs';\nexport default () => { fs.readFileSync(new URL('./v.txt', import.meta.url), 'utf8'); };\n")
	const spec = "import { expect, it } from 'vitest';\nit('passes', () => { expect(1).toBe(1); });\n"
	writeProjectFile(t, projDir, "p1/a.test.ts", spec)
	writeProjectFile(t, projDir, "p2/b.test.ts", spec)
	assertVitestSummary(t, projDir, "2 files, 0 cached, 2 run")
	assertVitestSummary(t, projDir, summaryBothHit)

	writeProjectFile(t, projDir, "p2/b.test.ts", spec+"// edited\nit('more', () => {});\n")
	assertVitestSummary(t, projDir, summaryOneRerun)
	for range 3 {
		assertVitestSummary(t, projDir, summaryBothHit)
	}
	writeProjectFile(t, projDir, "p2/b.test.ts", spec)
	assertVitestSummary(t, projDir, summaryBothHit, "--project", "p2", "--project", "p1")
	assertVitestSummary(t, projDir, "1 file, 1 cached, 0 run", "--project", "p2")

	writeProjectFile(t, projDir, "p1/v.txt", "v2\n")
	assertVitestSummary(t, projDir, "2 files, 0 cached, 2 run")
	assertVitestSummary(t, projDir, summaryBothHit)
}
