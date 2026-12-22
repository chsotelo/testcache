package vitest

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chsotelo/testcache/internal/runlog"
	"github.com/chsotelo/testcache/internal/runner"
)

// What the scripts inside Vitest report reaches the log of a verification too.
func TestVerifyIngestsScriptEvents(t *testing.T) {
	projDir, _ := setupFixtureCopy(t)
	writeFixtureFile(t, filepath.Join(projDir, "tests", "events.test.ts"), `import { appendFileSync } from 'node:fs';
import { it } from 'vitest';
it('reports', () => {
  appendFileSync(process.env.TESTCACHE_EVENTS_FILE, JSON.stringify({ level: 'warn', component: 'worker', code: 'from_verify', msg: 'm' }) + '\n');
});
`)
	trace := runlog.NewTrace(runlog.Record{})
	_, code, _, errOut := runVerifyWithOpts(t, runner.RunOptions{WorkDir: projDir, Args: []string{"tests/events.test.ts"}, Trace: trace})
	events, err := json.Marshal(trace.CopyRecord().Events)
	if err != nil || code != 0 || !strings.Contains(string(events), "from_verify") {
		t.Fatalf("exit %d, events %s\n%s", code, events, errOut)
	}
}

// A file Vitest was given and said nothing about was not verified, whatever the exit code.
func TestVerifyFailsOnAFileWithoutResult(t *testing.T) {
	projDir := filepath.Join(t.TempDir(), "proj")
	t.Setenv("TESTCACHE_DIR", filepath.Join(t.TempDir(), "cache"))
	for _, dir := range []string{"node_modules/vitest/dist", "node_modules/.bin"} {
		if err := os.MkdirAll(filepath.Join(projDir, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFixtureFile(t, filepath.Join(projDir, "package.json"), `{"name":"p"}`)
	writeFixtureFile(t, filepath.Join(projDir, "node_modules", "vitest", "package.json"), `{"name":"vitest","version":"4.0.0"}`)
	// What tc asks Vitest before it lists the files: where it looks for tests.
	writeFixtureFile(t, filepath.Join(projDir, "node_modules", "vitest", "dist", "node.js"), `module.exports.createVitest = async (_mode, { root }) => ({
  config: { root },
  projects: [{ config: { root, include: ['**/*.test.ts'] } }],
  close: async () => {},
});
`)
	writeFixtureFile(t, filepath.Join(projDir, "a.test.ts"), "\n")
	// Lists one file and then writes a report that does not mention it.
	bin := filepath.Join(projDir, "node_modules", ".bin", "vitest")
	writeFixtureFile(t, bin, `#!/bin/sh
if [ "$1" = list ]; then
  printf '[{"file":"%s/a.test.ts"}]' "$PWD"
  exit 0
fi
printf '{"modules":[]}' > "$TESTCACHE_REPORT_FILE"
`)
	if err := os.Chmod(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	var out, errOut strings.Builder
	rep, code, err := New().Verify(context.Background(), runner.RunOptions{WorkDir: projDir, NoCache: true, Stdout: &out, Stderr: &errOut})
	if err != nil || code == 0 || len(rep.Unverified) != 1 || !strings.Contains(out.String(), "not verified") {
		t.Fatalf("exit %d err=%v report=%+v\n%s%s", code, err, rep, out.String(), errOut.String())
	}
}
