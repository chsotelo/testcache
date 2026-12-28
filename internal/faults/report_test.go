package faults_test

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

// TestUnwritableReportDropsTheRevalidatedPass: a file that runs again and fails must not keep
// its cached pass just because Vitest's report could not be written.
func TestUnwritableReportDropsTheRevalidatedPass(t *testing.T) {
	parallel(t)
	p := newProject(t)
	deadline := time.Now().Add(5 * time.Second)
	// After the deadline the test puts a directory where the report goes, and fails.
	p.write("tests/b.test.ts", fmt.Sprintf(`import { mkdirSync } from 'node:fs';
import { expect, it } from 'vitest';

it('passes until the deadline', () => {
  if (Date.now() >= %d) {
    const report = process.env.TESTCACHE_REPORT_FILE;
    if (report) mkdirSync(report, { recursive: true });
    expect.fail('past the deadline');
  }
});
`, deadline.UnixMilli()))
	p.same(0, "cold run")

	time.Sleep(time.Until(deadline))
	config := filepath.Join(p.config, "config.json")
	writeFile(t, config, `{"revalidateRate":1}`)
	p.same(1, "revalidation without a report")
	writeFile(t, config, `{"revalidateRate":0}`)
	p.same(1, "run after the lost report")
}
