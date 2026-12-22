package vitest

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/chsotelo/testcache/internal/runner"
)

const (
	passingTest = "import { expect, it } from 'vitest';\nit('passes', () => { expect(1).toBe(1); });\n"
	failingTest = "import { expect, it } from 'vitest';\nit('fails', () => { expect(1).toBe(2); });\n"
)

func configWith(test string) string {
	return "import { defineConfig } from 'vitest/config';\nexport default defineConfig({ test: { " + test + " } });\n"
}

// emptyProject is a fixture copy without its tests, with the given files.
func emptyProject(t *testing.T, files map[string]string) string {
	t.Helper()
	projDir, _ := setupFixtureCopy(t)
	for _, dir := range []string{"tests", "src"} {
		if err := os.RemoveAll(filepath.Join(projDir, dir)); err != nil {
			t.Fatal(err)
		}
	}
	writeProjectFile(t, projDir, "vitest.config.ts", configWith(""))
	for rel, content := range files {
		writeProjectFile(t, projDir, rel, content)
	}
	return projDir
}

// expectExit runs tc and wants the exit status plain Vitest would give.
func expectExit(t *testing.T, dir string, wantFailure bool, args ...string) string {
	t.Helper()
	code, out, errOut := runVitestFixture(t, dir, false, args...)
	if (code != 0) != wantFailure {
		t.Fatalf("tc %v: exit %d, want failure=%v\n%s\n%s", args, code, wantFailure, out, errOut)
	}
	return out
}

// primed runs twice: the second run is served from the cache.
func primed(t *testing.T, dir string, args ...string) {
	t.Helper()
	expectExit(t, dir, false, args...)
	if out := expectExit(t, dir, false, args...); !strings.Contains(out, "0 run") {
		t.Fatalf("tc %v: expected a full hit:\n%s", args, out)
	}
}

func TestNewTestFilesAreDiscovered(t *testing.T) {
	projDir := emptyProject(t, map[string]string{
		"vitest.config.ts": configWith("include: ['**/*.test.ts', '**/*.check.ts', '../shared/**/*.ext.ts'], includeSource: ['lib/**/*.ts']"),
		"a.test.ts":        passingTest,
		"lib/math.ts":      "export const one = 1;\n",
	})
	primed(t, projDir, "run")
	for name, content := range map[string]string{
		"build/new.test.ts":  failingTest,
		"dist/new.test.ts":   failingTest,
		"first.check.ts":     failingTest,
		"lib/math.ts":        "export const one = 1;\nif (import.meta.vitest) { const { it, expect } = import.meta.vitest; it('in source', () => expect(one).toBe(2)); }\n",
		"../shared/b.ext.ts": failingTest,
	} {
		path := filepath.Join(projDir, filepath.FromSlash(name))
		previous, readErr := os.ReadFile(path)
		writeProjectFile(t, projDir, name, content)
		// Vitest 3 excludes dist by default, so there plain Vitest passes too.
		excluded := strings.HasPrefix(name, "dist/") && fixtureMajor() == 3
		expectExit(t, projDir, !excluded, "run")
		if readErr == nil {
			writeProjectFile(t, projDir, name, string(previous))
		} else if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		expectExit(t, projDir, false, "run")
	}
}

// A new source file changes no test list: the next run must not ask Vitest again.
func TestNewSourceFileKeepsTheStoredList(t *testing.T) {
	projDir := emptyProject(t, map[string]string{"a.test.ts": passingTest})
	primed(t, projDir, "run")
	writeProjectFile(t, projDir, "src/unrelated.ts", "export {};\n")
	_, _, errOut := runVitestVerbose(t, projDir, "run")
	if !strings.Contains(errOut, "(cache, 1 files)") {
		t.Fatalf("expected the stored test list:\n%s", errOut)
	}
}

func runVitestVerbose(t *testing.T, projDir string, args ...string) (int, string, string) {
	t.Helper()
	t.Setenv("TC_VERBOSE", "1")
	defer t.Setenv("TC_VERBOSE", "")
	return runVitestFixture(t, projDir, false, args...)
}

func TestAFilterNamingAFileStillSelectsEveryMatch(t *testing.T) {
	projDir := emptyProject(t, map[string]string{"a.test.ts": passingTest, "sub/a.test.ts": failingTest})
	expectExit(t, projDir, true, "run", "a.test.ts")
	expectExit(t, projDir, true, "run", "a.test.ts")
}

// Running one file must not also run every file whose path contains its path.
func TestRunningAFileDoesNotRunItsNamesakes(t *testing.T) {
	projDir := emptyProject(t, map[string]string{"a.test.ts": passingTest, "sub/a.test.ts": passingTest})
	primed(t, projDir, "run")
	writeProjectFile(t, projDir, "a.test.ts", passingTest+"// edited\nit('more', () => {});\nimport { it as _ } from 'vitest';\n")
	out := expectExit(t, projDir, false, "run")
	if !strings.Contains(out, "Test Files  2 passed (2)") || !strings.Contains(out, "1 cached, 1 run") {
		t.Fatalf("expected one file run and one replayed:\n%s", out)
	}
}

// Vitest before 3.1 has no configureVitest hook. The files with a cached pass must not run
// again there because one other file has to.
func TestOnlyTheMissesRunWithoutConfigureVitest(t *testing.T) {
	// With CI set Vitest colors its output, which splits the text compared below.
	t.Setenv("NO_COLOR", "1")
	const older = `import { defineConfig } from 'vitest/config';
const older = {
  name: 'older-vitest',
  configResolved(config) {
    for (const plugin of config.plugins) if (plugin.name.startsWith('testcache:')) delete plugin.configureVitest;
  },
};
export default defineConfig({ plugins: [older] });
`
	projDir := emptyProject(t, map[string]string{"vitest.config.ts": older, "a.test.ts": passingTest, "b.test.ts": passingTest})
	expectExit(t, projDir, false, "run")
	writeProjectFile(t, projDir, "a.test.ts", passingTest+"it('more', () => {});\n")
	out := expectExit(t, projDir, false, "run")
	if !strings.Contains(out, "Test Files  1 passed (1)") || !strings.Contains(out, "1 cached, 1 run") {
		t.Fatalf("expected Vitest to run the edited file alone:\n%s", out)
	}
}

func TestALineFilterIsNeverDropped(t *testing.T) {
	projDir := emptyProject(t, map[string]string{"a.test.ts": failingTest, "b.test.ts": passingTest})
	primed(t, projDir, "run", "b.test.ts")
	expectExit(t, projDir, true, "run", "a.test.ts:2", "b.test.ts")
}

func TestConfigIsPartOfTheKey(t *testing.T) {
	who := func(name string) string {
		return "import { defineConfig } from 'vitest/config';\nexport default defineConfig({ define: { WHO: '\"" + name + "\"' } });\n"
	}
	projDir := emptyProject(t, map[string]string{
		"vitest.config.ts": who("one"),
		"vite.config.ts":   who("two"),
		"a.test.ts":        "import { expect, it } from 'vitest';\ndeclare const WHO: string;\nit('is one', () => { expect(WHO).toBe('one'); });\n",
	})
	primed(t, projDir, "run", "--config", "vitest.config.ts")
	expectExit(t, projDir, true, "run", "--config", "vite.config.ts")
	expectExit(t, projDir, true, "run", "--config", "vite.config.ts")
}

func TestConfigRootAndDirectoryAreVitests(t *testing.T) {
	needsMarker := "import { existsSync } from 'node:fs';\nimport { expect, it } from 'vitest';\nit('sees the marker', () => { expect(existsSync('marker.txt')).toBe(true); });\n"
	projDir := emptyProject(t, map[string]string{"pkg/a.test.ts": needsMarker, "marker.txt": "here\n"})
	pkg := filepath.Join(projDir, "pkg")
	primed(t, projDir, "run", "pkg")
	// The same file run from its own directory: another working directory and another root.
	expectExit(t, pkg, true, "run")
	// --root keeps the caller's working directory, as plain Vitest does.
	expectExit(t, projDir, false, "run", "--root", "pkg")
}

// Vitest 3 and 4 find a config in a parent of the root; --config is relative to the root.
func TestConfigLookupIsVitests(t *testing.T) {
	needs := func(who string) string {
		return "import { expect, it } from 'vitest';\ndeclare const WHO: string;\nit('who', () => { expect(WHO).toBe('" + who + "'); });\n"
	}
	who := func(name string) string {
		return "import { defineConfig } from 'vitest/config';\nexport default defineConfig({ define: { WHO: '\"" + name + "\"' } });\n"
	}
	projDir := emptyProject(t, map[string]string{
		"vitest.config.ts":     who("outer"),
		"pkg/vitest.config.ts": who("inner"),
		"pkg/a.test.ts":        needs("inner"),
	})
	primed(t, projDir, "run", "--root", "pkg", "--config", "vitest.config.ts")

	if strings.HasPrefix(fixtureDirName(), "fixture-vitest5") {
		return
	}
	nested := emptyProject(t, map[string]string{"vitest.config.ts": who("outer"), "pkg/a.test.ts": needs("outer")})
	primed(t, filepath.Join(nested, "pkg"), "run")
	writeProjectFile(t, nested, "vitest.config.ts", who("changed"))
	expectExit(t, filepath.Join(nested, "pkg"), true, "run")
}

func TestNodeOptionsIsPartOfTheKey(t *testing.T) {
	projDir := emptyProject(t, map[string]string{
		"pre.cjs":   "globalThis.PRE = 1;\n",
		"a.test.ts": "import { expect, it } from 'vitest';\nit('pre', () => { expect((globalThis as any).PRE).toBe(1); });\n",
	})
	t.Setenv("NODE_OPTIONS", "--require "+filepath.Join(projDir, "pre.cjs"))
	primed(t, projDir, "run")
	t.Setenv("NODE_OPTIONS", "")
	expectExit(t, projDir, true, "run")
}

// A report written for a machine lists every file, replayed or not.
func TestReportFilesAreNeverServedPartially(t *testing.T) {
	projDir := emptyProject(t, map[string]string{"a.test.ts": passingTest})
	primed(t, projDir, "run")
	args := []string{"run", "--reporter=junit", "--outputFile=o.xml"}
	expectExit(t, projDir, false, args...)
	data, err := os.ReadFile(filepath.Join(projDir, "o.xml"))
	if err != nil || !strings.Contains(string(data), "a.test.ts") {
		t.Fatalf("the report must list the file: %v\n%s", err, data)
	}
	writeProjectFile(t, projDir, "testcache.json", `{"partialReports": true, "revalidateRate": 0}`)
	args = []string{"run", "--reporter=default", "--reporter=json"}
	expectExit(t, projDir, false, args...)
	// tc's own lines go to stderr, so that stdout stays readable for the machine.
	_, out, errOut := runVitestFixture(t, projDir, false, args...)
	if strings.Contains(out, "tc:") || !strings.Contains(errOut, "0 run") {
		t.Fatalf("expected a hit that keeps stdout clean:\n%s\n%s", out, errOut)
	}
}

func TestABrokenTCStillRunsTheTests(t *testing.T) {
	projDir := emptyProject(t, map[string]string{"a.test.ts": passingTest, "b.test.ts": passingTest})
	writeProjectFile(t, projDir, "testcache.json", "{not json")
	out := expectExit(t, projDir, false, "run")
	if !strings.Contains(out, "2 passed") {
		t.Fatalf("expected a plain run:\n%s", out)
	}
	if err := os.Remove(filepath.Join(projDir, "testcache.json")); err != nil {
		t.Fatal(err)
	}
	blocked := filepath.Join(projDir, "not-a-directory")
	writeProjectFile(t, projDir, "not-a-directory", "")
	t.Setenv("TESTCACHE_DIR", filepath.Join(blocked, "cache"))
	if out := expectExit(t, projDir, false, "run"); !strings.Contains(out, "2 passed") {
		t.Fatalf("expected a plain run:\n%s", out)
	}
}

// Vitest hashes every path from the root config's root, so every shard of a suite with
// projects must too, whatever its cache knows.
func TestShardsOfProjectsCoverEveryFileOnce(t *testing.T) {
	files := map[string]string{
		"vitest.config.ts": configWith("projects: [{ test: { name: 'pa', root: './pa' } }, { test: { name: 'pb', root: './pb' } }]"),
	}
	var want []string
	for _, project := range []string{"pa", "pb"} {
		for _, n := range []string{"0", "1", "2", "3", "4", "5"} {
			rel := project + "/" + project + n + ".test.ts"
			files[rel] = passingTest
			want = append(want, filepath.Base(rel))
		}
	}
	projDir := emptyProject(t, files)
	ran := func(shard string) []string {
		out := expectExit(t, projDir, false, "run", "--reporter=verbose", "--shard="+shard)
		var got []string
		for _, name := range want {
			if strings.Contains(out, name) {
				got = append(got, name)
			}
		}
		return got
	}
	cold := ran("1/2")
	warm := ran("2/2")
	all := append(append([]string(nil), cold...), warm...)
	sort.Strings(all)
	sort.Strings(want)
	if strings.Join(all, " ") != strings.Join(want, " ") {
		t.Fatalf("shards cover %v\nshard 1: %v\nshard 2: %v", all, cold, warm)
	}
}

func TestRunPlainKeepsTheSubcommandWhereItIs(t *testing.T) {
	projDir := emptyProject(t, map[string]string{"a.test.ts": passingTest, "run.test.ts": passingTest})
	var out strings.Builder
	code, err := RunPlain(context.Background(), runner.RunOptions{
		WorkDir: projDir, Args: []string{"--reporter=dot", "run"}, Stdout: &out, Stderr: &out,
	})
	if err != nil || code != 0 || !strings.Contains(out.String(), "2 passed") {
		t.Fatalf("expected both files: %d %v\n%s", code, err, out.String())
	}
	expectExit(t, projDir, false, "--reporter=dot", "run")
	writeProjectFile(t, projDir, "a.test.ts", failingTest)
	expectExit(t, projDir, true, "--reporter=dot", "run")
}
