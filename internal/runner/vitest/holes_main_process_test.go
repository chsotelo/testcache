package vitest

// Regression tests for inputs only the Vite main process or the code around a test file sees,
// and for runs whose passes must not be stored.

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

const mainConfig = `import { defineConfig } from 'vitest/config';
import { readFileSync } from 'node:fs';

const data = (name: string) => readFileSync(new URL('./data/' + name, import.meta.url), 'utf8');

export default defineConfig({
  define: { __FROM_CONFIG__: JSON.stringify(data('define.txt')) },
  plugins: [
    {
      name: 'fixture-virtual',
      resolveId(id) { if (id === 'virtual:data') return '\0virtual:data'; },
      load(id) { if (id === '\0virtual:data') return 'export default ' + JSON.stringify(data('virtual.txt')); },
    },
    {
      name: 'fixture-box',
      transform(code, id) { if (id.endsWith('.box')) return code.replace(/^@@.*$/gm, ''); },
    },
    {
      name: 'fixture-paths',
      configResolved() { readFileSync(new URL('./package.json', import.meta.url), 'utf8'); },
    },
  ],
  test: {
    css: true,
    environment: './setup/environment.ts',
    globalSetup: './setup/global.ts',
    snapshotSerializers: ['./setup/serializer.ts'],
  },
});
`

const globalSetupSource = `import { readFileSync } from 'node:fs';
export default function ({ provide }) {
  provide('seed', readFileSync('data/seed.txt', 'utf8'));
  provide('env', process.env.HOLE_GLOBAL ?? 'unset');
}
`

const serializerSource = `import { prefix } from './prefix';
export default { test: (v) => typeof v === 'string', serialize: (v) => prefix + v };
`

func environmentSource() string {
	return `import { readFileSync } from 'node:fs';
export default {
  name: 'fixture-env',
  transformMode: 'ssr',
  viteEnvironment: 'ssr',
  setup(global) {
    global.fromEnvironment = readFileSync('data/environment.txt', 'utf8') + (process.env.HOLE_ENVIRONMENT ?? '');
    return { teardown() {} };
  },
};
`
}

type mainCase struct {
	name, test string
	mutate     func(t *testing.T, projDir string) (revert func())
}

func rewrite(rel, before, after string) func(t *testing.T, projDir string) func() {
	return func(t *testing.T, projDir string) func() {
		t.Helper()
		writeProjectFile(t, projDir, rel, after)
		return func() { writeProjectFile(t, projDir, rel, before) }
	}
}

func setEnv(key, value string) func(t *testing.T, projDir string) func() {
	return func(t *testing.T, _ string) func() {
		t.Setenv(key, value)
		return func() {}
	}
}

// boxed has a function nothing calls, so only the side-effect import makes it a dependency.
func boxed(value string) string {
	return "(globalThis as any).boxed = '" + value + "';\nexport function unused() {}\n"
}

func mainProcessCases() []mainCase {
	body := func(expect string) string {
		return "import { expect, inject, it } from 'vitest';\n" + expect
	}
	return []mainCase{
		{"configread", body("declare const __FROM_CONFIG__: string;\nit('t', () => expect(__FROM_CONFIG__).toBe('v1'));\n"), rewrite("data/define.txt", "v1", "v2")},
		{"globalfile", body("it('t', () => expect(inject('seed' as never)).toBe('v1'));\n"), rewrite("data/seed.txt", "v1", "v2")},
		{"globalenv", body("it('t', () => expect(inject('env' as never)).toBe('unset'));\n"), setEnv("HOLE_GLOBAL", "set")},
		{"virtual", body("import v from 'virtual:data';\nit('t', () => expect(v).toBe('v1'));\n"), rewrite("data/virtual.txt", "v1", "v2")},
		{"css", body("import css from '../src/a.css?inline';\nit('t', () => expect(css).toContain('red'));\n"), rewrite("src/b.css", ".b { color: red; }\n", ".b { color: blue; }\n")},
		{"box", body("import '../src/thing.box';\nit('t', () => expect((globalThis as any).boxed).toBe('v1'));\n"), rewrite("src/boxed.ts", boxed("v1"), boxed("v2"))},
		{"serializer", body("it('t', () => expect('x').toMatchInlineSnapshot(`p:x`));\n"), rewrite("setup/prefix.ts", "export const prefix = 'p:';\n", "export const prefix = 'q:';\n")},
		{"envfile", body("it('t', () => expect((globalThis as any).fromEnvironment).toBe('v1'));\n"), rewrite("data/environment.txt", "v1", "v2")},
		{"envvariable", body("it('t', () => expect((globalThis as any).fromEnvironment).toBe('v1'));\n"), setEnv("HOLE_ENVIRONMENT", "x")},
		{"nodeoptions", body("it('t', () => expect(typeof navigator).toBe('object'));\n"), func(t *testing.T, _ string) func() {
			t.Setenv("NODE_OPTIONS", "--no-experimental-global-navigator")
			return func() { t.Setenv("NODE_OPTIONS", "") }
		}},
	}
}

func TestVitestObservedMainProcess(t *testing.T) {
	projDir := setupFullFixtureCopy(t)
	for rel, content := range map[string]string{
		"vitest.config.ts": mainConfig, "setup/global.ts": globalSetupSource, "setup/serializer.ts": serializerSource,
		"setup/prefix.ts": "export const prefix = 'p:';\n", "setup/environment.ts": environmentSource(),
		"data/define.txt": "v1", "data/seed.txt": "v1", "data/virtual.txt": "v1", "data/environment.txt": "v1",
		"src/a.css": "@import './b.css';\n", "src/b.css": ".b { color: red; }\n",
		"src/thing.box": "@@script\nimport './boxed';\n@@end\n", "src/boxed.ts": boxed("v1"),
		"src/plain.ts":             "export const plain = () => 1;\n",
		"tests/hole-plain.test.ts": "import { expect, it } from 'vitest';\nimport { plain } from '../src/plain';\nit('t', () => expect(plain()).toBe(1));\n",
	} {
		writeProjectFile(t, projDir, rel, content)
	}
	cases := mainProcessCases()
	targets := []string{holeTarget("plain")}
	for _, c := range cases {
		writeProjectFile(t, projDir, holeTarget(c.name), c.test)
		targets = append(targets, holeTarget(c.name))
	}
	ageFixtureTree(t, projDir)
	if code, out, errOut := runVitestFixture(t, projDir, false, targets...); code != 0 {
		t.Fatalf("cold run failed (%d):\n%s\n%s", code, out, errOut)
	}
	for _, target := range targets {
		if entry := mustExplain(t, projDir, target); len(entry) != 1 || !entry[0].Cached {
			t.Errorf("not cached after a pass: %+v", entry)
		}
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			revert := c.mutate(t, projDir)
			defer revert()
			assertRunOutcome(t, projDir, holeTarget(c.name), runExpectation{summarySubstr: summaryOneRun, wantFailure: true})
			// What one module reads is not an input of the tests that do not load it.
			if c.name == "css" || c.name == "virtual" || c.name == "box" {
				assertRunOutcome(t, projDir, holeTarget("plain"), runExpectation{summarySubstr: summaryOneHit})
			}
		})
	}
	t.Run("one module edit", func(t *testing.T) {
		writeProjectFile(t, projDir, "src/plain.ts", "export const plain = () => 2;\n")
		assertRunOutcome(t, projDir, holeTarget("plain"), runExpectation{summarySubstr: summaryOneRun, wantFailure: true})
		assertRunOutcome(t, projDir, holeTarget("virtual"), runExpectation{summarySubstr: summaryOneHit})
	})
}

const coverageProvider = `const provider = {
  name: 'custom', initialize() {}, resolveOptions() { return this.options; }, clean() {}, onAfterSuiteRun() {},
  generateCoverage() { return {}; }, reportCoverage() {}, onTestRunStart() {}, onTestFailure() {}, onEnabled() {},
};
export default {
  startCoverage() {}, takeCoverage() {}, stopCoverage() {},
  getProvider() { return { ...provider, initialize(vitest) { this.options = vitest.config.coverage; } }; },
};
`

type storeCase struct {
	name, config string
	files        map[string]string
	// reason is why nothing is stored; empty when the pass must be stored.
	reason string
}

func storeCases() []storeCase {
	config := func(test string) string {
		return "import { defineConfig } from 'vitest/config';\nexport default defineConfig({ test: { " + test + " } });\n"
	}
	return []storeCase{
		{"globalspawn", config("globalSetup: './setup.ts'"), map[string]string{"setup.ts": "import { execSync } from 'node:child_process';\nexport default () => { execSync('true'); };\n"}, "spawned a process"},
		{"configspawn", "import { execSync } from 'node:child_process';\nexecSync('true');\n" + config(""), nil, "spawned a process"},
		{"coverage", config("coverage: { enabled: true, provider: 'custom', customProviderModule: './provider.mjs' }"), map[string]string{"provider.mjs": coverageProvider}, "coverage is enabled"},
		{"jsonreporter", config("reporters: ['default', 'json'], outputFile: 'out.json'"), nil, "json reporter"},
		{"ignorederrors", config("dangerouslyIgnoreUnhandledErrors: true"), map[string]string{
			"tests/hole-store.test.ts": "import { expect, it } from 'vitest';\nit('t', async () => { Promise.reject(new Error('ignored')); await new Promise((r) => setTimeout(r, 20)); expect(1).toBe(1); });\n",
		}, ""},
		{"hooktimeout", config("hookTimeout: 1"), nil, ""},
		{"globalconnect", config("globalSetup: './setup.ts'"), map[string]string{"setup.ts": "export default async () => { await fetch('http://127.0.0.1:9').catch(() => {}); };\n"}, "opened a connection"},
		{"customreporter", config("reporters: ['default', './reporter.mjs']"), map[string]string{"reporter.mjs": "export default class { onFinished() {} }\n"}, "reporter is configured"},
		{"consolereporters", config("reporters: ['default', 'verbose', 'dot']"), nil, ""},
	}
}

func TestVitestStoringRules(t *testing.T) {
	for _, c := range storeCases() {
		t.Run(c.name, func(t *testing.T) {
			projDir := setupFullFixtureCopy(t)
			writeProjectFile(t, projDir, "vitest.config.ts", c.config)
			writeProjectFile(t, projDir, "tests/hole-store.test.ts", "import { expect, it } from 'vitest';\nit('t', () => expect(1).toBe(1));\n")
			for rel, content := range c.files {
				writeProjectFile(t, projDir, rel, content)
			}
			target := holeTarget("store")
			code, out, errOut := runVitestFixture(t, projDir, false, target)
			if code != 0 {
				t.Fatalf("run failed (%d):\n%s\n%s", code, out, errOut)
			}
			if c.reason != "" {
				assertExplainContains(t, projDir, target, c.reason)
				return
			}
			assertRunOutcome(t, projDir, target, runExpectation{summarySubstr: summaryOneHit})
		})
	}
}

func TestVitestParallelSetupFileIsObserved(t *testing.T) {
	projDir := setupFullFixtureCopy(t)
	writeProjectFile(t, projDir, "vitest.config.ts", "import { defineConfig } from 'vitest/config';\nexport default defineConfig({ test: { setupFiles: ['./setup.ts'], sequence: { setupFiles: 'parallel' } } });\n")
	writeProjectFile(t, projDir, "setup.ts", "import { readFileSync } from 'node:fs';\n(globalThis as any).seed = readFileSync('data/seed.txt', 'utf8');\n")
	writeProjectFile(t, projDir, "data/seed.txt", "v1")
	writeProjectFile(t, projDir, "tests/hole-parallel.test.ts", "import { expect, it } from 'vitest';\nit('t', () => expect((globalThis as any).seed).toBe('v1'));\n")
	assertRunsThenHits(t, projDir, holeTarget("parallel"))
	writeProjectFile(t, projDir, "data/seed.txt", "v2")
	assertRunOutcome(t, projDir, holeTarget("parallel"), runExpectation{summarySubstr: summaryOneRun, wantFailure: true})
}

func TestVitestPartialReportsAllowsReportReporters(t *testing.T) {
	projDir := setupFullFixtureCopy(t)
	t.Setenv("TESTCACHE_PARTIAL_REPORTS", "1")
	writeProjectFile(t, projDir, "vitest.config.ts", "import { defineConfig } from 'vitest/config';\nexport default defineConfig({ test: { reporters: ['default', 'json'], outputFile: 'out.json' } });\n")
	assertRunsThenHits(t, projDir, "tests/a.test.ts")
}

// A bail lets files still running finish as passed with their remaining tests skipped.
func TestVitestBailDoesNotStoreCutShortFiles(t *testing.T) {
	projDir := setupFullFixtureCopy(t)
	writeProjectFile(t, projDir, "vitest.config.ts", "import { defineConfig } from 'vitest/config';\nexport default defineConfig({ test: { bail: 1, maxWorkers: 2, minWorkers: 2 } });\n")
	wait := "const wait = (ms: number) => new Promise((r) => setTimeout(r, ms));\n"
	writeProjectFile(t, projDir, "tests/hole-fails.test.ts", "import { expect, it } from 'vitest';\n"+wait+"it('fails', async () => { await wait(700); expect(1).toBe(2); });\n")
	writeProjectFile(t, projDir, "tests/hole-slow.test.ts", "import { it } from 'vitest';\n"+wait+"it('first', async () => { await wait(2000); });\nit('second', () => {});\n")
	if code, out, _ := runVitestFixture(t, projDir, false, holeTarget("fails"), holeTarget("slow")); code == 0 {
		t.Fatalf("expected a failing run:\n%s", out)
	}
	if entry := mustExplain(t, projDir, holeTarget("slow")); len(entry) != 1 || entry[0].Cached {
		t.Fatalf("a file cut short by bail was stored: %+v", entry)
	}
}

// Vite names a module by its real path, so only git's list of symlinks, or the walk of the
// project when git does not track it, shows the link.
func TestVitestRetargetedSymlinkImport(t *testing.T) {
	for name, gitArgs := range map[string][][]string{
		"tracked":   {{"init", "-q"}, {"add", "src", "tests"}},
		"untracked": {{"init", "-q"}},
		"no git":    nil,
	} {
		t.Run(name, func(t *testing.T) { checkRetargetedImport(t, gitArgs) })
	}
}

func checkRetargetedImport(t *testing.T, gitArgs [][]string) {
	t.Helper()
	projDir := setupFullFixtureCopy(t)
	writeProjectFile(t, projDir, "src/v1/mod.ts", "export const value = 'one';\n")
	writeProjectFile(t, projDir, "src/v2/mod.ts", "export const value = 'two';\n")
	if err := os.Symlink("v1", filepath.Join(projDir, "src", "cur")); err != nil {
		t.Fatal(err)
	}
	writeProjectFile(t, projDir, "tests/hole-link.test.ts", "import { expect, it } from 'vitest';\nimport { value } from '../src/cur/mod';\nit('t', () => expect(value).toBe('one'));\n")
	for _, args := range gitArgs {
		cmd := exec.Command("git", append([]string{"-C", projDir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	ageFixtureTree(t, projDir)
	assertRunsThenHits(t, projDir, holeTarget("link"))
	relink("src/cur", "v2")(t, projDir)
	assertRunOutcome(t, projDir, holeTarget("link"), runExpectation{summarySubstr: summaryOneRun, wantFailure: true})
}
