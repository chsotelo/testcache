package main

import (
	"path/filepath"
	"testing"
)

// `pnpm vitest run` in a package with its own "vitest" script runs that script: tc-shell
// must hand it to the real shell.
func TestScriptShellLeavesThePackageScriptNamedVitest(t *testing.T) {
	bin := buildTC(t)
	p := newFakeProject(t, 0)
	tools := filepath.Join(filepath.Dir(p.dir), "tools")
	writeFile(t, filepath.Join(tools, "pnpm"), "#!/bin/sh\necho PNPM \"$@\"\n", 0o755)
	writeFile(t, filepath.Join(p.dir, "package.json"), `{"scripts":{"vitest":"vitest --config strict.mjs"}}`, 0o644)
	path := "PATH=" + tools + ":" + filepath.Join(p.dir, "node_modules", ".bin") + ":/usr/bin:/bin"

	got := bin.runShell(t, shellCall{args: []string{"-c", "pnpm vitest run"}, dir: p.dir, env: []string{path}})
	if got.stdout != "PNPM vitest run\n" || got.status.ExitStatus() != 0 {
		t.Fatalf("stdout=%q stderr=%q", got.stdout, got.stderr)
	}
}
