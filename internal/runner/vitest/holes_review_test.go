package vitest

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const reviewConfig = "review.config.ts"

func reviewConfigSource(head, top, test string) string {
	return head + "\nexport default { " + top + " test: { include: ['review/**/*.test.ts'], " + test + " } };\n"
}

func setupReview(t *testing.T, files map[string]string) string {
	t.Helper()
	projDir := setupFullFixtureCopy(t)
	if _, ok := files[reviewConfig]; !ok {
		writeReviewFile(t, projDir, reviewConfig, reviewConfigSource("", "", ""))
	}
	for rel, content := range files {
		writeReviewFile(t, projDir, rel, content)
	}
	return projDir
}

func writeReviewFile(t *testing.T, projDir, rel, content string) {
	t.Helper()
	writeProjectFile(t, projDir, rel, content)
}

func runReview(t *testing.T, projDir string) (int, string) {
	t.Helper()
	code, out, errOut := runVitestFixture(t, projDir, false, "--config", reviewConfig)
	return code, out + errOut
}

func plainReview(t *testing.T, projDir string) (int, string) {
	t.Helper()
	cmd := exec.Command(filepath.Join(projDir, "node_modules", ".bin", "vitest"), "run", "--config", reviewConfig)
	cmd.Dir = projDir
	cmd.Env = append(os.Environ(), "TC_DISABLE=1", "NODE_OPTIONS=")
	out, _ := cmd.CombinedOutput()
	return cmd.ProcessState.ExitCode(), string(out)
}

// warmReview requires the second run with nothing changed to be served from the cache.
func warmReview(t *testing.T, projDir string) {
	t.Helper()
	if code, out := runReview(t, projDir); code != 0 {
		t.Fatalf("cold run failed:\n%s", out)
	}
	if code, out := runReview(t, projDir); code != 0 || !strings.Contains(out, "1 cached, 0 run") {
		t.Fatalf("no hit with nothing changed, code=%d:\n%s", code, out)
	}
}

func failsLikePlainReview(t *testing.T, projDir string) {
	t.Helper()
	if code, out := plainReview(t, projDir); code == 0 {
		t.Fatalf("plain vitest still passes, the case proves nothing:\n%s", out)
	}
	if code, out := runReview(t, projDir); code == 0 {
		t.Fatalf("false pass:\n%s", out)
	}
}

func reviewTest(header, assertion string) string {
	return "import { expect, inject, it, vi } from 'vitest';\n" + header + "\nit('t', async () => { " + assertion + " });\n"
}

type reviewCase struct {
	name   string
	files  map[string]string
	change map[string]string
}

func runReviewCases(t *testing.T, cases []reviewCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			projDir := setupReview(t, c.files)
			warmReview(t, projDir)
			for rel, content := range c.change {
				writeReviewFile(t, projDir, rel, content)
			}
			failsLikePlainReview(t, projDir)
		})
	}
}

// Two projects with their own roots: each resolves "/" and __mocks__ against its own.
func TestReviewProjectRootsInStaticAnalysis(t *testing.T) {
	count := "it('g', () => { expect(Object.keys(names())).toHaveLength(1); });"
	own := testSource("const names = () => import.meta.glob('/data/*.txt');\n" + count)
	shared := testSource("import { names } from '../../shared/names';\n" + count)
	for name, test := range map[string]string{"own": own, "shared": shared} {
		for _, changed := range []string{"one", "two"} {
			for variant, extra := range map[string]string{"default": "", "extends": "extends: true,"} {
				c := projectInputCase{
					rootedCase: rootedCase{extra: extra, files: map[string]string{
						"shared/names.ts":          "export const names = () => import.meta.glob('/data/*.txt');\n",
						"projects/one/data/a.txt":  "a",
						"projects/two/data/a.txt":  "a",
						ownTestRel:                 test,
						"projects/two/own.test.ts": test,
					}},
					change: map[string]string{"projects/" + changed + "/data/b.txt": "b"},
					// A module both projects transform carries the globs of both.
					reachesBoth: name == "shared",
				}
				t.Run(name+" "+changed+" "+variant, c.run)
			}
		}
	}
}

// Each Vite mode keeps what its projects loaded, so switching back still hits.
func TestReviewProjectInputsPerMode(t *testing.T) {
	config := `import { defineConfig } from 'vitest/config';
export default defineConfig(({ mode }) => ({
  test: { projects: [{ extends: true, test: { name: 'one', include: ['review/*.test.ts'], setupFiles: ['./' + mode + '.setup.ts'] } }] },
}));
`
	if fixtureDirName() == "fixture-vitest3" {
		config = strings.Replace(config, "projects:", "workspace:", 1)
	}
	projDir := setupReview(t, map[string]string{
		reviewConfig:       config,
		"test.setup.ts":    "export {};\n",
		"other.setup.ts":   "export {};\n",
		"review/a.test.ts": testSource("it('t', () => { expect(1).toBe(1); });"),
	})
	run := func(mode string) string {
		code, out, errOut := runVitestFixture(t, projDir, false, "--config", reviewConfig, "--mode", mode)
		if code != 0 {
			t.Fatalf("mode %s failed:\n%s%s", mode, out, errOut)
		}
		return out
	}
	run("test")
	run("other")
	if out := run("test"); !strings.Contains(out, "1 cached, 0 run") {
		t.Fatalf("switching the mode back missed:\n%s", out)
	}
}

// A replay prints the whole output again, so a file past the limit is not cached at all.
func TestReviewConsoleOutputBound(t *testing.T) {
	for name, c := range map[string]struct{ repeat, second string }{
		"small": {"'x'.repeat(1000)", "1 cached, 0 run"},
		"huge":  {"'x'.repeat(2 << 20)", "0 cached, 1 run"},
	} {
		t.Run(name, func(t *testing.T) {
			projDir := setupReview(t, map[string]string{
				"review/a.test.ts": testSource("it('t', () => { console.log(" + c.repeat + "); expect(1).toBe(1); });"),
			})
			runReview(t, projDir)
			if code, out := runReview(t, projDir); code != 0 || !strings.Contains(out, c.second) {
				t.Fatalf("code=%d, want %q:\n%.2000s", code, c.second, out[max(0, len(out)-2000):])
			}
		})
	}
}

// Vitest itself refuses two projects of one name, so tc never has to tell them apart.
func TestReviewDuplicateProjectNames(t *testing.T) {
	list := "projects: ['projects/a', 'projects/b']"
	if fixtureDirName() == "fixture-vitest3" {
		list = "workspace: ['projects/a', 'projects/b']"
	}
	unit := "export default { test: { name: 'unit', include: ['*.test.ts'] } };\n"
	test := testSource("it('t', () => { expect(1).toBe(1); });")
	projDir := setupReview(t, map[string]string{
		reviewConfig:                  "export default { test: { " + list + " } };\n",
		"projects/a/vitest.config.ts": unit,
		"projects/b/vitest.config.ts": unit,
		"projects/a/a.test.ts":        test,
		"projects/b/b.test.ts":        test,
	})
	plainCode, plain := plainReview(t, projDir)
	code, out := runReview(t, projDir)
	t.Logf("plain=%d tc=%d\n%s\n%s", plainCode, code, plain, out)
	if (plainCode == 0) != (code == 0) {
		t.Fatalf("tc and plain vitest disagree: plain=%d tc=%d", plainCode, code)
	}
}

// The forms the syntax filter could miss name modules whose inputs are recorded anyway.
func TestReviewCommentedSyntax(t *testing.T) {
	test := reviewTest("import { v } from './barrel';", "await import(/* c */ './fx'); expect(v).toBe(1); expect(globalThis.fx).toBe(1);")
	files := map[string]string{
		"review/barrel.ts": "export * /* c */ from './leaf';\n",
		"review/leaf.ts":   "export const v = 1;\n",
		"review/fx.ts":     "globalThis.fx = 1;\n",
		"review/a.test.ts": test,
	}
	runReviewCases(t, []reviewCase{
		{name: "star", files: files, change: map[string]string{"review/leaf.ts": "export const v = 2;\n"}},
		{name: "dynamic", files: files, change: map[string]string{"review/fx.ts": "globalThis.fx = 2;\n"}},
	})
}

func TestReviewRequiredJSONInvalidates(t *testing.T) {
	req := "import { createRequire } from 'node:module';\nconst req = createRequire(import.meta.url);"
	runReviewCases(t, []reviewCase{
		{
			name: "createRequire",
			files: map[string]string{
				"data/cfg.json":    "{\"v\": 1}",
				"review/a.test.ts": reviewTest(req, "expect(req('../data/cfg.json').v).toBe(1);"),
			},
			change: map[string]string{"data/cfg.json": "{\"v\": 2}"},
		},
		{
			name: "cjs helper",
			files: map[string]string{
				"data/cfg.json":    "{\"v\": 1}",
				"review/h.cjs":     "module.exports = require('../data/cfg.json');\n",
				"review/a.test.ts": reviewTest(req, "expect(req('./h.cjs').v).toBe(1);"),
			},
			change: map[string]string{"data/cfg.json": "{\"v\": 2}"},
		},
	})
}

// answerServer answers every connection with the content of a file outside the project.
func answerServer(t *testing.T) (addr, answer string) {
	t.Helper()
	answer = filepath.Join(t.TempDir(), "answer")
	writeFixtureFile(t, answer, "one")
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			data, _ := os.ReadFile(answer)
			_, _ = conn.Write(data)
			_ = conn.Close()
		}
	}()
	return listener.Addr().String(), answer
}

const fakeClient = `const net = require('node:net');
const cp = require('node:child_process');
exports.exec = (file) => String(cp.execFileSync('cat', [file]));
exports.query = (port) => new Promise((done, fail) => {
  let out = '';
  net.connect(port, '127.0.0.1').on('data', (d) => { out += d; }).on('end', () => done(out)).on('error', fail);
});
`

const clientImport = "import { createRequire } from 'node:module';\nconst client = createRequire(import.meta.url)('./vendor/node_modules/fakedb/index.cjs');"

func globalSetupFilesFor(body string) map[string]string {
	return map[string]string{
		reviewConfig:                           reviewConfigSource("", "", "globalSetup: ['./global.ts'],"),
		"vendor/node_modules/fakedb/index.cjs": fakeClient,
		"global.ts":                            clientImport + "\nexport default async ({ provide }) => { " + body + " };\n",
		"review/a.test.ts":                     reviewTest("", "expect(inject('v')).toBe('one');"),
	}
}

func TestReviewGlobalSetupThroughLibraries(t *testing.T) {
	addr, answer := answerServer(t)
	_, port, _ := strings.Cut(addr, ":")
	bodies := map[string]string{
		"spawn":         "provide('v', client.exec(`%FILE%`));",
		"spawn awaited": "await null; provide('v', client.exec(`%FILE%`));",
		"connection":    "provide('v', await client.query(" + port + "));",
		"own socket": "const { connect } = await import('node:net'); provide('v', await new Promise((done) => { let out = ''; " +
			"connect(" + port + ", '127.0.0.1').on('data', (d) => { out += d; }).on('end', () => done(out)); }));",
	}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			writeFixtureFile(t, answer, "one")
			projDir := setupReview(t, globalSetupFilesFor(strings.ReplaceAll(body, "%FILE%", answer)))
			if code, out := runReview(t, projDir); code != 0 {
				t.Fatalf("cold run failed:\n%s", out)
			}
			writeFixtureFile(t, answer, "two")
			failsLikePlainReview(t, projDir)
		})
	}
}

// A library that starts a process while an ordinary config loads keeps the project cacheable.
func TestReviewConfigToolingKeepsHits(t *testing.T) {
	_, answer := answerServer(t)
	head := clientImport + "\nconst revision = client.exec(`" + answer + "`);"
	projDir := setupReview(t, map[string]string{
		reviewConfig:                           reviewConfigSource(head, "define: { __REV__: JSON.stringify(revision) },", ""),
		"vendor/node_modules/fakedb/index.cjs": fakeClient,
		"review/a.test.ts":                     reviewTest("", "expect(1).toBe(1);"),
	})
	warmReview(t, projDir)
}

func TestReviewGlobalSetupListsEnvNames(t *testing.T) {
	files := map[string]string{
		reviewConfig:       reviewConfigSource("", "", "globalSetup: ['./global.ts'],"),
		"global.ts":        "export default ({ provide }) => provide('flags', Object.keys(process.env).filter((k) => k.startsWith('TCFEATURE_')));\n",
		"review/a.test.ts": reviewTest("", "expect(inject('flags')).toEqual([]);"),
	}
	projDir := setupReview(t, files)
	warmReview(t, projDir)
	t.Setenv("TCFEATURE_A", "1")
	failsLikePlainReview(t, projDir)
}

func pluginFiles(hooks string) map[string]string {
	head := `import fs from 'node:fs';
import { fileURLToPath } from 'node:url';
const at = (p) => fileURLToPath(new URL(p, import.meta.url));
let seen;
const plugin = {
  name: 'seen',
  ` + hooks + `,
  resolveId(id) { if (id === 'virtual:seen') return '\0seen'; },
  load(id) { if (id === '\0seen') return 'export default ' + JSON.stringify(seen); },
};`
	return map[string]string{
		reviewConfig:  reviewConfigSource(head, "plugins: [plugin],", ""),
		"routes/a.ts": "export {};\n",
	}
}

func TestReviewPluginSetupHookListings(t *testing.T) {
	test := func(want string) string {
		return reviewTest("import seen from 'virtual:seen';", "expect(seen).toEqual("+want+");")
	}
	var cases []reviewCase
	for _, hook := range []string{"config", "configResolved", "buildStart"} {
		list := pluginFiles(hook + "() { seen = fs.readdirSync(at('./routes')); }")
		list["review/a.test.ts"] = test("['a.ts']")
		exists := pluginFiles(hook + "() { seen = fs.existsSync(at('./override.flag')); }")
		exists["review/a.test.ts"] = test("false")
		cases = append(cases,
			reviewCase{name: hook + " readdir", files: list, change: map[string]string{"routes/b.ts": "export {};\n"}},
			reviewCase{name: hook + " exists", files: exists, change: map[string]string{"override.flag": "1"}})
	}
	runReviewCases(t, cases)
}

func TestReviewStaticAnalysisForms(t *testing.T) {
	keys := func(call string, want string) string {
		return reviewTest("", "expect(Object.keys("+call+")).toHaveLength("+want+");")
	}
	runReviewCases(t, []reviewCase{
		{
			name: "generic mock",
			files: map[string]string{
				"review/real.ts": "export const v = () => 'real';\n",
				"review/a.test.ts": reviewTest("import { v } from './real';\nvi.mock<Record<string, () => void>>('./real');",
					"expect(v()).toBeUndefined();"),
			},
			change: map[string]string{"review/__mocks__/real.ts": "export const v = () => 'mocked';\n"},
		},
		{
			name: "glob options as const",
			files: map[string]string{
				"data/a.txt":       "a",
				"review/a.test.ts": keys("import.meta.glob('./*.txt', { base: '../data' } as const)", "1"),
			},
			change: map[string]string{"data/b.txt": "b"},
		},
		{
			name: "glob group",
			files: map[string]string{
				"data/x/a.txt":     "a",
				"review/a.test.ts": keys("import.meta.glob('../data/(x|y)/*.txt')", "1"),
			},
			change: map[string]string{"data/x/b.txt": "b"},
		},
		{
			name: "negated extglob",
			files: map[string]string{
				"items/x/a.txt":    "a",
				"review/a.test.ts": keys("import.meta.glob('../items/!(z)/*.txt')", "1"),
			},
			change: map[string]string{"items/x/b.txt": "b"},
		},
	})
}

// A glob that leaves the repository cannot be listed: it must not be cached.
func TestReviewGlobOutsideTheRepository(t *testing.T) {
	projDir := setupReview(t, map[string]string{
		"review/a.test.ts": reviewTest("", "expect(Object.keys(import.meta.glob('../../outside/*.txt'))).toHaveLength(1);"),
	})
	if err := os.Mkdir(filepath.Join(projDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeReviewFile(t, projDir, "../outside/a.txt", "a")
	if code, out := runReview(t, projDir); code != 0 {
		t.Fatalf("cold run failed:\n%s", out)
	}
	writeReviewFile(t, projDir, "../outside/b.txt", "b")
	failsLikePlainReview(t, projDir)
}
