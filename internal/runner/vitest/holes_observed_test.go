package vitest

// Regression tests for inputs a test depends on without its code running them: what it reads
// through less common calls, how imports resolve and what the hooks see after afterAll. Each
// case passes, is replayed, and after its mutation must run again and fail as plain Vitest
// would.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type holeCase struct {
	// name is the test file, tests/hole-<name>.test.ts.
	name  string
	files map[string]string
	// links maps a symlink made before the first run to its target.
	links map[string]string
	// test is the body of the test file, after the vitest import.
	test   string
	mutate func(t *testing.T, projDir string)
	// uncacheable, when set, is the reason a pass is never stored; there is no mutation then.
	uncacheable string
	// minVitest is the first fixture major with the API the case uses.
	minVitest int
}

func holeTarget(name string) string { return "tests/hole-" + name + ".test.ts" }

func put(path, content string) func(t *testing.T, projDir string) {
	return func(t *testing.T, projDir string) {
		t.Helper()
		writeProjectFile(t, projDir, path, content)
	}
}

func relink(link, target string) func(t *testing.T, projDir string) {
	return func(t *testing.T, projDir string) {
		t.Helper()
		abs := filepath.Join(projDir, filepath.FromSlash(link))
		if err := os.Remove(abs); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, abs); err != nil {
			t.Fatal(err)
		}
	}
}

func fixtureMajor() int {
	switch name := fixtureDirName(); {
	case strings.HasPrefix(name, "fixture-vitest3"):
		return 3
	case strings.HasPrefix(name, "fixture-vitest5"):
		return 5
	}
	return 4
}

// runHoleCases runs all cases of a batch in one project: cold, replayed, mutated.
func runHoleCases(t *testing.T, projDir string, cases []holeCase) {
	t.Helper()
	var targets []string
	var active []holeCase
	for _, c := range cases {
		if fixtureMajor() < c.minVitest {
			continue
		}
		for rel, content := range c.files {
			writeProjectFile(t, projDir, rel, content)
		}
		for link, target := range c.links {
			if err := os.Symlink(target, filepath.Join(projDir, filepath.FromSlash(link))); err != nil {
				t.Fatal(err)
			}
		}
		writeProjectFile(t, projDir, holeTarget(c.name), "import { expect, it, vi, beforeAll, afterAll } from 'vitest';\n"+c.test)
		active = append(active, c)
		targets = append(targets, holeTarget(c.name))
	}
	ageFixtureTree(t, projDir)
	code, out, errOut := runVitestFixture(t, projDir, false, targets...)
	if code != 0 {
		t.Fatalf("cold run failed (%d):\n%s\n%s", code, out, errOut)
	}
	for _, c := range active {
		entry := mustExplain(t, projDir, holeTarget(c.name))
		switch {
		case len(entry) != 1:
			t.Errorf("%s: explain returned %+v", c.name, entry)
		case c.uncacheable != "":
			if entry[0].Cached || !strings.Contains(entry[0].Reason, c.uncacheable) {
				t.Errorf("%s: want uncacheable %q, got %+v", c.name, c.uncacheable, entry[0])
			}
		case !entry[0].Cached:
			t.Errorf("%s: not cached after a pass: %s", c.name, entry[0].Reason)
		}
	}
	for _, c := range active {
		if c.mutate != nil {
			c.mutate(t, projDir)
		}
	}
	for _, c := range active {
		if c.mutate == nil {
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			code, out, _ := runVitestFixture(t, projDir, false, holeTarget(c.name))
			if code == 0 || strings.Contains(out, "1 cached") {
				t.Fatalf("stale pass (exit %d):\n%s", code, out)
			}
		})
	}
}

// textCase passes while the named call returns the first version of a file.
func textCase(name, call string) holeCase {
	file := "data/" + name + ".txt"
	return holeCase{
		name:   name,
		files:  map[string]string{file: "v1"},
		test:   fmt.Sprintf("import fs from 'node:fs';\nimport fsp from 'node:fs/promises';\nit('reads', async () => { const p = '%s'; expect(String(%s)).toContain('v1'); });\n", file, call),
		mutate: put(file, "v2 changed"),
	}
}

// fileAccessCases copy into outside, a directory beyond the repository.
func fileAccessCases(outside string) []holeCase {
	readFd := "(() => { const b = Buffer.alloc(2); fs.readSync(fs.openSync(p, 'r'), b, 0, 2, 0); return b; })()"
	return []holeCase{
		textCase("opensync", readFd),
		textCase("fspopen", "await (await fsp.open(p)).readFile('utf8')"),
		textCase("copy", "(fs.copyFileSync(p, '"+outside+"/copy'), fs.readFileSync('"+outside+"/copy'))"),
		{
			name:   "cpdir",
			files:  map[string]string{"data/cpdir/one.txt": "v1"},
			test:   "import fs from 'node:fs';\nit('copies a tree', () => { fs.cpSync('data/cpdir', '" + outside + "/cpdir', { recursive: true }); expect(fs.readFileSync('" + outside + "/cpdir/one.txt', 'utf8')).toContain('v1'); });\n",
			mutate: put("data/cpdir/one.txt", "v2 changed"),
		},
		textCase("loadenvfile", "(process.loadEnvFile(p.replace('txt', 'env')), process.env.HOLE_LOADED)"),
		{
			name:   "comment",
			files:  map[string]string{"src/licensed.ts": "// marker-one\nexport const licensed = 1;\n"},
			test:   "import fs from 'node:fs';\nit('keeps the header', () => { expect(fs.readFileSync('src/licensed.ts', 'utf8')).toContain('marker-one'); });\n",
			mutate: put("src/licensed.ts", "// marker-two\nexport const licensed = 1;\n"),
		},
		{
			name:   "rawimport",
			files:  map[string]string{"src/rawsrc.ts": "// marker-one\nexport const raw = 1;\n"},
			test:   "import text from '../src/rawsrc.ts?raw';\nit('keeps the header', () => { expect(text).toContain('marker-one'); });\n",
			mutate: put("src/rawsrc.ts", "// marker-two\nexport const raw = 1;\n"),
		},
		{
			name:  "chmod",
			files: map[string]string{"data/cli.sh": "#!/bin/sh\n"},
			test:  "import fs from 'node:fs';\nit('is readable', () => { expect(fs.statSync('data/cli.sh').mode & 0o100).toBe(0); });\n",
			mutate: func(t *testing.T, projDir string) {
				if err := os.Chmod(filepath.Join(projDir, "data", "cli.sh"), 0o755); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:  "entrytype",
			files: map[string]string{"data/types/item": "x"},
			test:  "import fs from 'node:fs';\nit('lists a file', () => { expect(fs.readdirSync('data/types', { withFileTypes: true })[0].isFile()).toBe(true); });\n",
			mutate: func(t *testing.T, projDir string) {
				item := filepath.Join(projDir, "data", "types", "item")
				if err := os.Remove(item); err != nil {
					t.Fatal(err)
				}
				writeProjectFile(t, projDir, "data/types/item/inner", "x")
			},
		},
		{
			name:   "recursive",
			files:  map[string]string{"data/deep/a/one": "1"},
			test:   "import fs from 'node:fs';\nit('lists all', () => { expect(fs.readdirSync('data/deep', { recursive: true })).toHaveLength(2); });\n",
			mutate: put("data/deep/a/two", "2"),
		},
		symlinkReadCase("linkread", "fs.readFileSync('data/linkread/cur.txt', 'utf8')", "v1"),
		symlinkReadCase("readlink", "fs.readlinkSync('data/readlink/cur.txt')", "v1.txt"),
		symlinkReadCase("realpath", "fs.realpathSync('data/realpath/cur.txt')", "v1.txt"),
	}
}

func symlinkReadCase(name, call, want string) holeCase {
	dir := "data/" + name
	return holeCase{
		name:   name,
		files:  map[string]string{dir + "/v1.txt": "v1", dir + "/v2.txt": "v2"},
		links:  map[string]string{dir + "/cur.txt": "v1.txt"},
		test:   fmt.Sprintf("import fs from 'node:fs';\nit('follows', () => { expect(%s).toContain('%s'); });\n", call, want),
		mutate: relink(dir+"/cur.txt", "v2.txt"),
	}
}

func resolutionCases() []holeCase {
	value := func(v string) string { return "export const value = '" + v + "';\n" }
	expectValue := func(spec string) string {
		return "import { value } from '" + spec + "';\nit('resolves', () => { expect(value).toBe('one'); });\n"
	}
	return []holeCase{
		{
			name:   "shadowjs",
			files:  map[string]string{"src/shadow/foo.ts": value("one")},
			test:   expectValue("../src/shadow/foo"),
			mutate: put("src/shadow/foo.js", value("two")),
		},
		{
			name:   "shadowindex",
			files:  map[string]string{"src/idx/foo/index.ts": value("one")},
			test:   expectValue("../src/idx/foo"),
			mutate: put("src/idx/foo.ts", value("two")),
		},
		{
			name: "manifest",
			files: map[string]string{
				"src/pkg/package.json": `{"main":"a.ts"}`, "src/pkg/a.ts": value("one"), "src/pkg/b.ts": value("two"),
			},
			test:   expectValue("../src/pkg"),
			mutate: put("src/pkg/package.json", `{"main":"b.ts"}`),
		},
		{
			name: "starbarrel",
			files: map[string]string{
				"src/star/index.ts": "export * from './a1';\nexport const later = () => 1;\n",
				"src/star/a1.ts":    value("one"), "src/star/a2.ts": value("two"),
			},
			test:   expectValue("../src/star"),
			mutate: put("src/star/index.ts", "export * from './a2';\nexport const later = () => 1;\n"),
		},
		{
			name:   "cjsconst",
			files:  map[string]string{"src/consts.cjs": "exports.A = 1;\nexports.f = () => 2;\n"},
			test:   "import c from '../src/consts.cjs';\nit('reads a constant', () => { expect(c.A).toBe(1); });\n",
			mutate: put("src/consts.cjs", "exports.A = 3;\nexports.f = () => 2;\n"),
		},
		{
			name: "sideglob",
			files: map[string]string{
				"src/reg/reg.ts": "(globalThis as any).plugins = Object.keys(import.meta.glob('./p/*.ts'));\nexport function unused() {}\n",
				"src/reg/p/a.ts": "export const a = 1;\n",
			},
			test:   "import '../src/reg/reg';\nit('registers', () => { expect((globalThis as any).plugins).toHaveLength(1); });\n",
			mutate: put("src/reg/p/b.ts", "export const b = 1;\n"),
		},
		{
			name:   "importmock",
			files:  map[string]string{"src/mocked/dep.ts": "export const value = () => 'real';\n"},
			test:   "it('mocks', async () => { const m: any = await vi.importMock('../src/mocked/dep'); expect(m.value()).toBeUndefined(); });\n",
			mutate: put("src/mocked/__mocks__/dep.ts", "export const value = () => 'manual';\n"),
		},
	}
}

// A module loaded for its side effects through an expression whose value is thrown away.
func discardedImportCases() []holeCase {
	forms := map[string]string{
		"dynawait": "await import('../src/dynawait/setup');",
		"dynvoid":  "void import('../src/dynvoid/setup'); await vi.dynamicImportSettled();",
		"dynthen":  "await import('../src/dynthen/setup').then(() => {});",
		"dynall":   "await Promise.all([import('../src/dynall/setup')]);",
	}
	var out []holeCase
	for name, form := range forms {
		file := "src/" + name + "/setup.ts"
		source := func(v string) string {
			return "(globalThis as any)." + name + " = '" + v + "';\nexport function unused() {}\n"
		}
		out = append(out, holeCase{
			name:   name,
			files:  map[string]string{file: source("one")},
			test:   "it('loads', async () => { " + form + " expect((globalThis as any)." + name + ").toBe('one'); });\n",
			mutate: put(file, source("two")),
		})
	}
	return out
}

func TestVitestObservedDiscardedImports(t *testing.T) {
	runHoleCases(t, setupFullFixtureCopy(t), discardedImportCases())
}

func lifecycleCases() []holeCase {
	imports := "import fs from 'node:fs';\nimport { execSync } from 'node:child_process';\n"
	read := func(file string) string { return "expect(fs.readFileSync('" + file + "', 'utf8')).toBe('v1')" }
	return []holeCase{
		{
			name:   "cleanup",
			files:  map[string]string{"data/cleanup.txt": "v1"},
			test:   imports + "beforeAll(() => () => { " + read("data/cleanup.txt") + "; });\nit('passes', () => {});\n",
			mutate: put("data/cleanup.txt", "v2"),
		},
		{
			name:        "cleanupspawn",
			test:        imports + "beforeAll(() => () => { execSync('true'); });\nit('passes', () => {});\n",
			uncacheable: "spawned a process",
		},
		{
			name:      "aroundall",
			files:     map[string]string{"data/around.txt": "v1"},
			test:      imports + "import { aroundAll } from 'vitest';\naroundAll(async (run) => { await run(); " + read("data/around.txt") + "; });\nit('passes', () => {});\n",
			mutate:    put("data/around.txt", "v2"),
			minVitest: 4,
		},
		{
			name:   "structured",
			test:   "it('clones the environment', () => { expect(structuredClone({ env: process.env }).env.HOLE_CLONE).toBeUndefined(); });\n",
			mutate: func(t *testing.T, _ string) { t.Setenv("HOLE_CLONE", "1") },
		},
		{
			name:   "homedir",
			test:   "import os from 'node:os';\nit('has a home', () => { expect(os.homedir()).not.toContain('elsewhere'); });\n",
			mutate: func(t *testing.T, _ string) { t.Setenv("HOME", "/tmp/elsewhere") },
		},
		{
			name:        "dnsresolve",
			test:        "import dns from 'node:dns';\nit('asks', async () => { const r = new dns.Resolver({ timeout: 10, tries: 1 }); r.setServers(['127.0.0.1:9']); await new Promise((done) => r.resolve4('example.invalid', done)); });\n",
			uncacheable: "network access",
		},
		{
			name:   "githead",
			files:  map[string]string{".git/HEADCOPY": "v1"},
			test:   imports + "it('reads git', () => { " + read(".git/HEADCOPY") + "; });\n",
			mutate: put(".git/HEADCOPY", "v2"),
		},
	}
}

func TestVitestObservedFileAccess(t *testing.T) {
	projDir := setupFullFixtureCopy(t)
	writeProjectFile(t, projDir, "data/loadenvfile.env", "HOLE_LOADED=v1\n")
	cases := fileAccessCases(t.TempDir())
	for i := range cases {
		if cases[i].name == "loadenvfile" {
			cases[i].mutate = put("data/loadenvfile.env", "HOLE_LOADED=v2\n")
		}
	}
	runHoleCases(t, projDir, cases)
}

// The project directory is the repository root here, the case where its own listing used to be
// dropped.
func TestVitestRepositoryRootListing(t *testing.T) {
	projDir := setupFullFixtureCopy(t)
	if err := os.Mkdir(filepath.Join(projDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	runHoleCases(t, projDir, []holeCase{{
		name:   "rootlist",
		test:   "import fs from 'node:fs';\nit('has no marker', () => { expect(fs.readdirSync('.')).not.toContain('ROOT_MARKER'); });\n",
		mutate: put("ROOT_MARKER", "1"),
	}})
}

func TestVitestObservedResolution(t *testing.T) {
	runHoleCases(t, setupFullFixtureCopy(t), resolutionCases())
}

func TestVitestObservedLifecycle(t *testing.T) {
	runHoleCases(t, setupFullFixtureCopy(t), lifecycleCases())
}
