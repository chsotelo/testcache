package vitest

import (
	"path/filepath"
	"strings"
	"testing"
)

// Why a file was not cached is stored and logged, so it names the program that was spawned
// and never its arguments.
func TestSpawnReasonKeepsOnlyTheProgram(t *testing.T) {
	projDir := setupFullFixtureCopy(t)
	cases := map[string]string{
		"exec":  `execSync('TOKEN=hunter2 true --token hunter2');`,
		"shell": `spawnSync('true --token hunter2', { shell: true });`,
		"file":  `execFileSync('true', ['--token', 'hunter2']);`,
	}
	for name, call := range cases {
		target := "tests/" + name + ".test.ts"
		writeFixtureFile(t, filepath.Join(projDir, target), `import { execFileSync, execSync, spawnSync } from 'node:child_process';
import { it } from 'vitest';
it('spawns', () => { `+call+` });
`)
		assertRunOutcome(t, projDir, target, runExpectation{summarySubstr: summaryOneRun})
		entries := mustExplain(t, projDir, target)[0].Reason
		if !strings.Contains(entries, "spawned a process: true") || strings.Contains(entries, "hunter2") {
			t.Errorf("%s: unexpected reason %q", name, entries)
		}
	}
}
