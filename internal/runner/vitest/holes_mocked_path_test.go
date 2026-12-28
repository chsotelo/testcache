package vitest

import (
	"os"
	"path/filepath"
	"testing"
)

// The real module behind a vi.mock never loads, yet Vitest still resolves it: without the
// file the test fails. Its existence is an input, its content is not.
func TestVitestMockedModulePathIsAnInput(t *testing.T) {
	const (
		real   = "src/mocked/real.ts"
		manual = "src/mocked/__mocks__/real.ts"
		target = "tests/mocked-path.test.ts"
	)
	spec := func(mock string) string {
		return "import { expect, it, vi } from 'vitest';\nimport { val } from '../src/mocked/real';\n" +
			mock + "\nit('gets the mock', () => { expect(val()).toBe('manual'); });\n"
	}
	cases := map[string]map[string]string{
		"mocks dir": {manual: "export const val = () => 'manual';\n", target: spec("vi.mock('../src/mocked/real');")},
		"factory":   {target: spec("vi.mock('../src/mocked/real', () => ({ val: () => 'manual' }));")},
	}
	for name, files := range cases {
		t.Run(name, func(t *testing.T) {
			projDir := setupFullFixtureCopy(t)
			writeProjectFile(t, projDir, real, "export const val = () => 'real';\n")
			for rel, content := range files {
				writeProjectFile(t, projDir, rel, content)
			}
			assertRunsThenHits(t, projDir, target)

			writeProjectFile(t, projDir, real, "export const val = () => 'edited';\n")
			assertRunOutcome(t, projDir, target, runExpectation{summarySubstr: summaryOneHit})

			if err := os.Remove(filepath.Join(projDir, filepath.FromSlash(real))); err != nil {
				t.Fatal(err)
			}
			if code, out, _ := runVitestFixture(t, projDir, true, target); code == 0 {
				t.Skipf("plain Vitest passes without the mocked module:\n%s", out)
			}
			assertRunOutcome(t, projDir, target, runExpectation{summarySubstr: summaryOneRun, wantFailure: true})
		})
	}
}
