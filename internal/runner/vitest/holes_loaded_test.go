package vitest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const loadedTarget = "tests/loaded.test.ts"

const unusedSource = `export const label = 'x';
export function helper(): number {
  return 1;
}
`

// loadedProject is a test that uses one module of a barrel; the other is only loaded.
func loadedProject(t *testing.T) string {
	t.Helper()
	projDir := setupFullFixtureCopy(t)
	writeProjectFile(t, projDir, "src/barrel/used.ts", "export const used = () => 'used';\n")
	writeProjectFile(t, projDir, "src/barrel/unused.ts", unusedSource)
	writeProjectFile(t, projDir, "src/barrel/index.ts", "export * from './used';\nexport * from './unused';\n")
	writeProjectFile(t, projDir, loadedTarget, `import { expect, it } from 'vitest';
import { used } from '../src/barrel';
it('uses one export of the barrel', () => {
  expect((globalThis as { spoiled?: boolean }).spoiled).toBeUndefined();
  expect(used()).toBe('used');
});
`)
	assertRunsThenHits(t, projDir, loadedTarget)
	return projDir
}

func TestVitestLoadedUnusedModuleInvalidates(t *testing.T) {
	cases := []struct {
		name, content string
		fails         bool
	}{
		{"top-level throw", unusedSource + "throw new Error('boom');\n", true},
		{"top-level side effect", unusedSource + "(globalThis as { spoiled?: boolean }).spoiled = true;\n", true},
		{"import that throws", "import './bomb';\n" + unusedSource, true},
		{"syntax error", unusedSource + "export const = ;\n", true},
		{"unbalanced body", "export function helper(): number {\n  return (1;\n}\n", true},
		{"function hoisted and called", unusedSource + "const x = compute();\nfunction compute() {\n  throw new Error('boom');\n}\n", true},
		{"constant", strings.Replace(unusedSource, "'x'", "'y'", 1), false},
		{"deleted", "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			projDir := loadedProject(t)
			writeProjectFile(t, projDir, "src/barrel/bomb.ts", "throw new Error('bomb');\n")
			assertRunOutcome(t, projDir, loadedTarget, runExpectation{summarySubstr: summaryOneHit})
			if c.content == "" {
				if err := os.Remove(filepath.Join(projDir, "src", "barrel", "unused.ts")); err != nil {
					t.Fatal(err)
				}
			} else {
				writeProjectFile(t, projDir, "src/barrel/unused.ts", c.content)
			}
			assertExplainContains(t, projDir, loadedTarget, "src/barrel/unused.ts (")
			assertRunOutcome(t, projDir, loadedTarget, runExpectation{summarySubstr: summaryOneRun, wantFailure: c.fails})
		})
	}
}

func TestVitestLoadedUnusedModuleKeepsHits(t *testing.T) {
	projDir := loadedProject(t)
	for _, content := range []string{
		strings.Replace(unusedSource, "return 1;", "return 2;", 1),
		"// a note\n" + unusedSource,
	} {
		writeProjectFile(t, projDir, "src/barrel/unused.ts", content)
		assertRunOutcome(t, projDir, loadedTarget, runExpectation{summarySubstr: summaryOneHit})
	}
}

// A function called while its module loads makes the module a whole dependency.
func TestVitestFunctionCalledAtLoadIsWhole(t *testing.T) {
	projDir := loadedProject(t)
	const src = "export const value = compute();\nfunction compute() {\n  return 'v1';\n}\n"
	writeProjectFile(t, projDir, "src/barrel/unused.ts", src)
	assertRunOutcome(t, projDir, loadedTarget, runExpectation{summarySubstr: summaryOneRun})
	writeProjectFile(t, projDir, "src/barrel/unused.ts", strings.Replace(src, "v1", "v2", 1))
	assertExplainContains(t, projDir, loadedTarget, "dependency changed: src/barrel/unused.ts")
}

func TestVitestRelatedSelectsLoadedModules(t *testing.T) {
	projDir := loadedProject(t)
	assertVitestSummary(t, projDir, "tc: 1 file, 1 cached, 0 run", "related", "--run", "--passWithNoTests", "src/barrel/unused.ts")
}

func TestVitestMissingLoadListRunsAgain(t *testing.T) {
	projDir := loadedProject(t)
	lists, err := filepath.Glob(filepath.Join(os.Getenv("TESTCACHE_DIR"), "*", "loads", "*.json"))
	if err != nil || len(lists) == 0 {
		t.Fatalf("no stored lists: %v %v", lists, err)
	}
	for _, p := range lists {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	assertRunOutcome(t, projDir, loadedTarget, runExpectation{summarySubstr: summaryOneRun})
}
