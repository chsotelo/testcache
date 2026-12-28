package faults_test

import (
	"fmt"
	"path/filepath"
	"testing"
)

// TestUnwritableReportDropsTheRevalidatedPass: a file that runs again and fails must not keep
// its cached pass just because Vitest's report could not be written.
func TestUnwritableReportDropsTheRevalidatedPass(t *testing.T) {
	parallel(t)
	p := newProject(t)
	path, flip := p.failSwitch()
	// Once the switch exists the test puts a directory where the report goes, and fails.
	p.write("tests/b.test.ts", fmt.Sprintf(`import { existsSync, mkdirSync } from 'node:fs';
import { expect, it } from 'vitest';

it('passes until the switch exists', () => {
  if (existsSync(%q)) {
    const report = process.env.TESTCACHE_REPORT_FILE;
    if (report) mkdirSync(report, { recursive: true });
    expect.fail('the switch exists');
  }
});
`, path))
	p.same(0, "cold run")

	flip()
	config := filepath.Join(p.config, "config.json")
	writeFile(t, config, `{"revalidateRate":1}`)
	p.same(1, "revalidation without a report")
	writeFile(t, config, `{"revalidateRate":0}`)
	p.same(1, "run after the lost report")
}
