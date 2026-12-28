package vitest

import (
	"os"
	"path/filepath"
	"testing"
)

// Without V8 coverage a pass is keyed on the static import graph. Vitest 3 keeps that graph
// elsewhere than later majors: found empty, an edited import left the old pass in place.
func TestVitestStaticGraphFallbackSeesImportedSources(t *testing.T) {
	t.Setenv("TESTCACHE_DISABLE_V8_COVERAGE", "1")
	projDir := setupFullFixtureCopy(t)
	assertRunsThenHits(t, projDir, targetATest)

	usedByA := filepath.Join(projDir, "src", "usedByA.ts")
	data, err := os.ReadFile(usedByA)
	if err != nil {
		t.Fatal(err)
	}
	writeProjectFile(t, projDir, "src/usedByA.ts", string(data)+"export const touched = 1;\n")
	assertExplainContains(t, projDir, targetATest, "src/usedByA.ts")
}
