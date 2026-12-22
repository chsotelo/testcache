package integrate

import (
	"os"
	"path/filepath"
	"testing"
)

func writeManifest(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, packageManifest), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// `pnpm vitest` runs a script named "vitest" before the binary: taking it over would drop
// the flags that script adds.
func TestPackageScriptNamedVitestIsNotTakenOver(t *testing.T) {
	root := t.TempDir()
	scripted := filepath.Join(root, "scripted")
	writeManifest(t, scripted, `{"scripts":{"vitest":"vitest --config strict.config.mjs"}}`)
	nested := filepath.Join(scripted, "src")
	broken := filepath.Join(root, "broken")
	writeManifest(t, broken, `{"scripts":`)
	plain := filepath.Join(root, "plain")
	writeManifest(t, plain, `{"scripts":{"test":"vitest run"}}`)

	rewriter := HookRewriter{HasVitest: func(string) bool { return true }, TC: "tc"}
	cases := []struct {
		dir, command string
		taken        bool
	}{
		{scripted, "pnpm vitest run", false},
		{nested, "yarn vitest run", false},
		{broken, "pnpm vitest run", false},
		{scripted, "pnpm run vitest run", false},
		{scripted, "npm run vitest -- run", false},
		{scripted, "npx vitest run", true},
		{scripted, "pnpm exec vitest run", true},
		{scripted, "vitest run", true},
		{plain, "pnpm vitest run", true},
		{plain, "yarn vitest run", true},
	}
	for _, tc := range cases {
		t.Run(filepath.Base(tc.dir)+" "+tc.command, func(t *testing.T) {
			plan := PlanScriptShell([]string{"-c", tc.command})
			if got := plan.Rewrite && !plan.RunsPackageScript(tc.dir); got != tc.taken {
				t.Errorf("script shell: taken=%v, want %v", got, tc.taken)
			}
			if _, got := rewriter.RewriteCommand(tc.command, tc.dir); got != tc.taken {
				t.Errorf("hook: taken=%v, want %v", got, tc.taken)
			}
		})
	}
	if _, changed := rewriter.RewriteCommand("cd scripted && pnpm vitest run", root); changed {
		t.Error("the manifest is the one of the directory after cd")
	}
}

func TestWatchCommandsAreNeverTakenOver(t *testing.T) {
	rewriter := HookRewriter{HasVitest: func(string) bool { return true }, TC: "tc"}
	for _, command := range []string{
		"vitest", "vitest dev", "vitest dev src/a", "vitest dev --run", "vitest --run dev",
		"vitest --no-color watch --run", "rtk vitest dev",
	} {
		if PlanScriptShell([]string{"-c", command}).Rewrite {
			t.Errorf("script shell took %q", command)
		}
		if _, changed := rewriter.RewriteCommand(command, t.TempDir()); changed {
			t.Errorf("hook rewrote %q", command)
		}
	}
	if !PlanScriptShell([]string{"-c", "vitest run dev"}).Rewrite {
		t.Error("after run, dev is only a filter")
	}
}

func TestQuoteShellPath(t *testing.T) {
	cases := []struct{ path, home, want string }{
		{"/home/u/.local/bin/tc", "/home/u", "~/.local/bin/tc"},
		{"/opt/tc/bin/tc", "/home/u", "/opt/tc/bin/tc"},
		{"/home/user2/tc", "/home/u", "/home/user2/tc"},
		{"/home/u/my tools/tc", "/home/u", "'/home/u/my tools/tc'"},
		{"/a'b/tc", "", `'/a'\''b/tc'`},
	}
	for _, tc := range cases {
		if got := quoteShellPath(tc.path, tc.home); got != tc.want {
			t.Errorf("quoteShellPath(%q, %q) = %q, want %q", tc.path, tc.home, got, tc.want)
		}
	}
}

// The hook names its own binary, and a command it wrote, old form or new, is left as it is.
func TestHookCallsItsOwnBinary(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	home, _ := os.UserHomeDir()
	self := quoteShellPath(exe, home)
	rewriter := NewHookRewriter()
	rewriter.HasVitest = func(string) bool { return true }
	dir := t.TempDir()

	got, changed := rewriter.RewriteCommand("rtk proxy npx vitest run a", dir)
	if want := hookPrefix + "rtk proxy " + self + " vitest run a"; !changed || got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	for _, done := range []string{got, hookPrefix + "tc vitest run", hookPrefix + "'/a b/tc' vitest run"} {
		if again, changed := rewriter.RewriteCommand(done, dir); changed {
			t.Errorf("rewrote %q again into %q", done, again)
		}
	}
}
