package vitest

import "testing"

// A directory named like a glob, such as a Next.js route group, is literal: only the include
// pattern is read as a glob.
func TestGlobPrefixKeepsTheBaseLiteral(t *testing.T) {
	t.Parallel()
	dir, rest := globPrefix("/home/u/app (web)/[id]", "./src/**/*.ts")
	if dir != "/home/u/app (web)/[id]/src" || rest != "**/*.ts" {
		t.Fatalf("got %q %q", dir, rest)
	}
	if !compileGlob("/home/u/app (web)", "**/*.test.ts").MatchString("/home/u/app (web)/a.test.ts") {
		t.Fatal("a file under such a directory must match")
	}
}
