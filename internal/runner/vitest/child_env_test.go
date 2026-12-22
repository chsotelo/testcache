package vitest

import (
	"slices"
	"strings"
	"testing"
)

// The Vitest entry the preload tells tc about is tc's own bookkeeping: no test may see it.
func TestChildEnvDropsTheVitestEntry(t *testing.T) {
	t.Setenv("TC_VITEST_ENTRY", "/x/vitest.mjs")
	if slices.ContainsFunc(buildChildEnv(), func(e string) bool { return strings.HasPrefix(e, "TC_VITEST_ENTRY=") }) {
		t.Fatal("TC_VITEST_ENTRY must not reach Vitest")
	}
}
