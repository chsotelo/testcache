package vitest

import (
	"strings"
	"testing"
)

// Vitest 5 hands an inline project the root plugins: adding tc's again makes it warn.
func TestVitestInlineProjectGetsOnePluginCopy(t *testing.T) {
	projDir := setupFullFixtureCopy(t)
	writeProjectFile(t, projDir, "vitest.config.ts", "export default { test: { projects: [{ test: { name: 'p', include: ['tests/a.test.ts'] } }, { extends: false, test: { name: 'q', include: ['tests/b.test.ts'] } }] } };\n")
	code, out, errOut := runVitestFixture(t, projDir, false)
	if code != 0 || strings.Contains(out+errOut, "same plugin") {
		t.Fatalf("code=%d\n%s\n%s", code, out, errOut)
	}
	assertVitestSummary(t, projDir, summaryBothHit)
}
