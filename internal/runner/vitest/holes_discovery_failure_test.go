package vitest

import (
	"path/filepath"
	"strings"
	"testing"
)

// When tc cannot list the test files, the run is Vitest's: it runs as if tc were not there,
// and the reason shown is the real one, not the Node warning printed before it.
func TestVitestDiscoveryFailureRunsPlainVitest(t *testing.T) {
	projDir, _ := setupFixtureCopy(t)
	writeFixtureFile(t, filepath.Join(projDir, "vitest.config.ts"), `import { defineConfig } from 'vitest/config';
if (process.argv.includes('list')) {
  process.emitWarning('noise before the real error');
  throw new Error('the config cannot be listed');
}
export default defineConfig({});
`)
	code, out, errOut := runVitestFixture(t, projDir, false, "run", "tests/a.test.ts")
	all := out + errOut
	if code != 0 {
		t.Fatalf("plain Vitest passes, so the run must pass:\n%s", all)
	}
	for _, want := range []string{"running plain vitest", "the config cannot be listed", "1 passed"} {
		if !strings.Contains(all, want) {
			t.Fatalf("missing %q in:\n%s", want, all)
		}
	}
	if strings.Contains(errOut, "list failed: (node:") {
		t.Fatalf("a Node warning hid the real error:\n%s", errOut)
	}
}

func TestToolFailureMessageSkipsNoise(t *testing.T) {
	cases := map[string]string{
		"(node:42) Warning: The 'NO_COLOR' env is ignored\n(Use `node --trace-warnings ...` to show where the warning was created)\nError: real cause\n    at x (y.js:1:1)": "Error: real cause",
		"(node:7) [DEP0040] DeprecationWarning: punycode\nfailed to load config":                                                                                            "failed to load config",
		"failed to load config from /p/vitest.config.ts\nError: the config cannot be listed\n    at file:///p/vitest.config.ts:4:9":                                         "failed to load config from /p/vitest.config.ts; Error: the config cannot be listed",
		"failed to load config\n⎯⎯⎯⎯ Collect Error ⎯⎯⎯⎯\nError: boom":                                                                                                       "failed to load config; Error: boom",
		"\x1b[31mfailed to load config\x1b[39m\n\x1b[31m⎯⎯\x1b[39m\x1b[41m Collect Error \x1b[49m\nError: boom":                                                             "failed to load config; Error: boom",
		"a\nb\nc\nd":                  "a; b; c",
		"only line":                   "only line",
		"(node:1) Warning: alone\n\n": "(node:1) Warning: alone",
		"":                            "",
	}
	for in, want := range cases {
		if got := toolFailureMessage(in); got != want {
			t.Errorf("toolFailureMessage(%q) = %q, want %q", in, got, want)
		}
	}
	if got := toolFailureMessage(strings.Repeat("x", 2*failureMessageBytes)); len(got) != failureMessageBytes+3 {
		t.Errorf("a long message must be cut, got %d bytes", len(got))
	}
}
