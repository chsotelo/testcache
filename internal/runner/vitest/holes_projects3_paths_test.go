package vitest

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chsotelo/testcache/internal/cache"
)

const (
	monoConfigRel = "mono.config.mjs"
	monoFlagEnv   = "TC_A_FLAG"
	monoHit       = "2 files, 2 cached, 0 run"
	monoOneRerun  = "2 files, 1 cached, 1 run"
)

func monoConfig(projects string) string {
	return "export default { test: { projects: [" + projects + "] } };\n"
}

// monoFiles is a monorepo of two path projects: "a" has its own config with a plugin of the
// repository, an installed plugin, a setup file and a .env; "b" has no config file at all.
func monoFiles() map[string]string {
	return map[string]string{
		monoConfigRel:             monoConfig("'packages/*'"),
		"packages/a/package.json": `{"name":"pkg-a","type":"module"}`,
		"packages/a/vitest.config.mjs": `import greet from './plugin.mjs';
import installed from 'tc-mono-plugin';
export default {
  define: { __FLAG__: JSON.stringify(process.env.TC_A_FLAG ?? 'none') },
  plugins: [greet(), installed()],
  test: { include: ['**/*.test.js'], setupFiles: ['./setup.js'] },
};
`,
		"packages/a/plugin.mjs": `import fs from 'node:fs';
export default () => ({
  name: 'greet',
  resolveId: (id) => (id === 'virtual:greet' ? '\0virtual:greet' : null),
  load(id) {
    if (id !== '\0virtual:greet') return null;
    return 'export default ' + JSON.stringify(fs.readFileSync(new URL('./greet.txt', import.meta.url), 'utf8').trim());
  },
});
`,
		"packages/a/greet.txt":                                "hello\n",
		"packages/a/installed.txt":                            "one\n",
		"packages/a/node_modules/tc-mono-plugin/package.json": `{"name":"tc-mono-plugin","type":"module","exports":"./index.js"}`,
		"packages/a/node_modules/tc-mono-plugin/index.js": `import fs from 'node:fs';
import path from 'node:path';
export default () => {
  let value = '';
  return {
    name: 'tc-mono-plugin',
    configResolved(config) {
      value = fs.readFileSync(path.join(config.root, 'installed.txt'), 'utf8').trim();
    },
    resolveId: (id) => (id === 'virtual:installed' ? '\0virtual:installed' : null),
    load: (id) => (id === '\0virtual:installed' ? 'export default ' + JSON.stringify(value) : null),
  };
};
`,
		"packages/a/setup.js":        "globalThis.fromSetup = 'ready';\n",
		"packages/a/.env":            "VITE_TC_A=env-one\n",
		"packages/a/src/value.js":    "export const value = 1;\n",
		"packages/a/items/one.js":    "export default 1;\n",
		"packages/a/src/unmocked.js": "export const real = () => 'real';\n",
		"packages/a/a.test.js": `import { expect, it, vi } from 'vitest';
import greeting from 'virtual:greet';
import installed from 'virtual:installed';
import { value } from './src/value.js';
import { real } from './src/unmocked.js';
vi.mock('./src/unmocked.js');
it('a', () => {
  expect(greeting).toBe('hello');
  expect(installed).toBe('one');
  expect(value).toBe(1);
  expect(globalThis.fromSetup).toBe('ready');
  expect(import.meta.env.VITE_TC_A).toBe('env-one');
  expect(__FLAG__).toBe('none');
  expect(Object.keys(import.meta.glob('./items/*.js'))).toHaveLength(1);
  expect(real()).toBeUndefined();
});
`,
		"packages/b/package.json": `{"name":"pkg-b","type":"module"}`,
		"packages/b/lib.js":       "export const two = 2;\n",
		"packages/b/b.test.js": `import { expect, it } from 'vitest';
import { two } from './lib.js';
it('b', () => { expect(two).toBe(2); });
`,
	}
}

func setupMono(t *testing.T, extra map[string]string) string {
	t.Helper()
	projDir := setupFullFixtureCopy(t)
	t.Setenv(monoFlagEnv, "")
	if err := os.Unsetenv(monoFlagEnv); err != nil {
		t.Fatal(err)
	}
	files := monoFiles()
	maps.Copy(files, extra)
	for rel, content := range files {
		writeProjectFile(t, projDir, rel, content)
	}
	ageFixtureTree(t, projDir)
	return projDir
}

func monoArgs(extra ...string) []string {
	return append([]string{"--config", monoConfigRel}, extra...)
}

func runMono(t *testing.T, projDir string, extra ...string) (int, string) {
	t.Helper()
	code, out, errOut := runVitestFixture(t, projDir, false, monoArgs(extra...)...)
	return code, out + errOut
}

func plainMono(t *testing.T, projDir string, extra ...string) (int, string) {
	t.Helper()
	args := append([]string{"run", "--config", monoConfigRel}, extra...)
	cmd := exec.Command(filepath.Join(projDir, "node_modules", ".bin", "vitest"), args...)
	cmd.Dir = projDir
	cmd.Env = append(os.Environ(), "TC_DISABLE=1", "NODE_OPTIONS=")
	out, err := cmd.CombinedOutput()
	if exit, ok := err.(*exec.ExitError); ok {
		return exit.ExitCode(), string(out)
	}
	if err != nil {
		t.Fatalf("plain vitest: %v", err)
	}
	return 0, string(out)
}

func wantMono(t *testing.T, projDir, summary string, extra ...string) {
	t.Helper()
	plain, plainOut := plainMono(t, projDir, extra...)
	code, out := runMono(t, projDir, extra...)
	if code != plain {
		t.Fatalf("tc exit %d, plain vitest %d\ntc:\n%s\nplain:\n%s", code, plain, out, plainOut)
	}
	if !strings.Contains(out, summary) {
		t.Fatalf("want %q:\n%s", summary, out)
	}
}

func warmMono(t *testing.T, projDir, summary string) {
	t.Helper()
	if plain, out := plainMono(t, projDir); plain != 0 {
		t.Fatalf("plain vitest fails, the case proves nothing:\n%s", out)
	}
	if code, out := runMono(t, projDir); code != 0 {
		t.Fatalf("cold run failed:\n%s", out)
	}
	for range 2 {
		wantMono(t, projDir, summary)
	}
}

func TestVitestPathProjectsAreCached(t *testing.T) {
	projDir := setupMono(t, nil)
	warmMono(t, projDir, monoHit)
}

func TestVitestPathProjectInputsInvalidateOnlyTheirProject(t *testing.T) {
	cases := []struct {
		name, rel, content string
		fails              bool
	}{
		{"source", "packages/a/src/value.js", "export const value = 2;\n", true},
		{"setup file", "packages/a/setup.js", "globalThis.fromSetup = 'no';\n", true},
		{"dotenv", "packages/a/.env", "VITE_TC_A=env-two\n", true},
		{"new dotenv", "packages/a/.env.test", "VITE_TC_A=env-test\n", true},
		{"file a local plugin loads", "packages/a/greet.txt", "bye\n", true},
		{"new file under a glob", "packages/a/items/two.js", "export default 2;\n", true},
		{"new __mocks__ file", "packages/a/src/__mocks__/unmocked.js", "export const real = () => 'mocked';\n", true},
		{"local plugin", "packages/a/plugin.mjs", "export default () => ({ name: 'greet', resolveId: (id) => (id === 'virtual:greet' ? 'g' : null), load: (id) => (id === 'g' ? 'export default 0' : null) });\n", true},
		{"other project's source", "packages/b/lib.js", "export const two = 3;\n", true},
		{"other project's manifest", "packages/b/package.json", `{"name":"pkg-b","type":"module","version":"2.0.0"}`, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			projDir := setupMono(t, nil)
			warmMono(t, projDir, monoHit)
			writeProjectFile(t, projDir, c.rel, c.content)
			if plain, out := plainMono(t, projDir); c.fails && plain == 0 {
				t.Fatalf("plain vitest still passes, the case proves nothing:\n%s", out)
			}
			wantMono(t, projDir, monoOneRerun)
		})
	}
}

// What an installed plugin reads while its config hooks run cannot be told from what another
// project's plugin reads there, so it re-runs both.
func TestVitestPathProjectInstalledPluginReadInvalidates(t *testing.T) {
	projDir := setupMono(t, nil)
	warmMono(t, projDir, monoHit)
	writeProjectFile(t, projDir, "packages/a/installed.txt", "two\n")
	wantMono(t, projDir, "2 files, 0 cached, 2 run")
}

// A generator that rewrites a declaration file and reads it back must not keep the project
// uncached.
func TestVitestPathProjectGeneratedDeclarationStaysCached(t *testing.T) {
	config := `import fs from 'node:fs';
import path from 'node:path';
export default {
  plugins: [{
    name: 'generator',
    async buildStart() {
      const file = path.join(import.meta.dirname, 'generated.d.ts');
      const before = await fs.promises.readFile(file, 'utf8').catch(() => '');
      await fs.promises.writeFile(file, before || 'export {};\\n');
    },
  }],
};
`
	projDir := setupMono(t, map[string]string{
		"packages/c/package.json":      `{"name":"pkg-c","type":"module"}`,
		"packages/c/vitest.config.mjs": config,
		"packages/c/c.test.js":         "import { it } from 'vitest';\nit('c', () => {});\n",
	})
	warmMono(t, projDir, "3 files, 3 cached, 0 run")
}

// An installed generator that scans a directory while Vite starts must see a file added to it.
func TestVitestPluginDirectoryScanSeesNewFiles(t *testing.T) {
	plugin := `import fs from 'node:fs';
import path from 'node:path';
export default () => {
  let last = '';
  return {
    name: 'tc-scan-plugin',
    async configResolved(config) {
      const dir = path.join(config.root, 'auto');
      for (const name of fs.readdirSync(dir).sort()) last = (await fs.promises.readFile(path.join(dir, name), 'utf8')).trim();
    },
    resolveId: (id) => (id === 'virtual:last' ? '\0virtual:last' : null),
    load: (id) => (id === '\0virtual:last' ? 'export default ' + JSON.stringify(last) : null),
  };
};
`
	config := "import scan from 'tc-scan-plugin';\nexport default { plugins: [scan()] };\n"
	files := map[string]string{
		"packages/c/package.json":                             `{"name":"pkg-c","type":"module"}`,
		"packages/c/vitest.config.mjs":                        config,
		"packages/c/node_modules/tc-scan-plugin/package.json": `{"name":"tc-scan-plugin","type":"module","exports":"./index.js"}`,
		"packages/c/node_modules/tc-scan-plugin/index.js":     plugin,
		"packages/c/auto/a.js":                                "one\n",
		"packages/c/c.test.js":                                "import { expect, it } from 'vitest';\nimport last from 'virtual:last';\nit('c', () => { expect(last).toBe('one'); });\n",
	}
	inline := monoConfig("{ extends: './packages/c/vitest.config.mjs', root: './packages/c', test: { name: 'c' } }")
	for name, projects := range map[string]string{"path": monoConfig("'packages/*'"), "inline": inline} {
		t.Run(name, func(t *testing.T) {
			files[monoConfigRel] = projects
			projDir := setupMono(t, files)
			if code, out := runMono(t, projDir); code != 0 {
				t.Fatalf("cold run failed:\n%s", out)
			}
			writeProjectFile(t, projDir, "packages/c/auto/b.js", "two\n")
			wantMono(t, projDir, "run")
		})
	}
}

// An env var only one package's config reads must re-run it. Config env reads are shared by
// the run, so the other package may run too.
func TestVitestPathProjectConfigEnvInvalidates(t *testing.T) {
	projDir := setupMono(t, nil)
	warmMono(t, projDir, monoHit)
	t.Setenv(monoFlagEnv, "changed")
	wantMono(t, projDir, "run")
	if code, out := runMono(t, projDir); code == 0 {
		t.Fatalf("false pass:\n%s", out)
	}
}

// loadEnv hands a config a variable it never names in process.env.
func TestVitestPathProjectLoadEnvInvalidates(t *testing.T) {
	config := `import { loadEnv } from 'vite';
const env = loadEnv('test', import.meta.dirname, '');
export default { define: { __FROM_ENV__: JSON.stringify(env.TC_A_FLAG ?? 'none') } };
`
	projDir := setupMono(t, map[string]string{
		"packages/c/package.json":      `{"name":"pkg-c","type":"module"}`,
		"packages/c/vitest.config.mjs": config,
		"packages/c/c.test.js":         "import { expect, it } from 'vitest';\nit('c', () => { expect(__FROM_ENV__).toBe('none'); });\n",
	})
	warmMono(t, projDir, "3 files, 3 cached, 0 run")
	t.Setenv(monoFlagEnv, "changed")
	if plain, _ := plainMono(t, projDir); plain == 0 {
		t.Fatal("plain vitest still passes: the case proves nothing")
	}
	if code, out := runMono(t, projDir); code == 0 {
		t.Fatalf("false pass:\n%s", out)
	}
}

func TestVitestPathProjectFormsAreCached(t *testing.T) {
	inline := "{ test: { name: 'inline', root: './inline', include: ['*.test.js'] } }"
	inlineFiles := map[string]string{"inline/i.test.js": "import { it } from 'vitest';\nit('i', () => {});\n"}
	cases := []struct{ name, projects, summary string }{
		{"directories", "'./packages/a', './packages/b'", monoHit},
		{"config file", "'./packages/a/vitest.config.mjs', './packages/b'", monoHit},
		{"mixed with inline", "'packages/*', " + inline, "3 files, 3 cached, 0 run"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			files := map[string]string{monoConfigRel: monoConfig(c.projects)}
			maps.Copy(files, inlineFiles)
			warmMono(t, setupMono(t, files), c.summary)
		})
	}
}

func TestVitestPathProjectFilterAndShard(t *testing.T) {
	projDir := setupMono(t, nil)
	warmMono(t, projDir, monoHit)
	wantMono(t, projDir, "1 file, 1 cached, 0 run", "--project", "pkg-a")
	wantMono(t, projDir, "1 file, 1 cached, 0 run", "--project", "!pkg-a")
	for _, shard := range []string{"--shard=1/2", "--shard=2/2"} {
		wantMono(t, projDir, "1 file, 1 cached, 0 run", shard)
	}
}

func TestVitestPathProjectNewPackageRuns(t *testing.T) {
	projDir := setupMono(t, nil)
	warmMono(t, projDir, monoHit)
	writeProjectFile(t, projDir, "packages/c/package.json", `{"name":"pkg-c","type":"module"}`)
	writeProjectFile(t, projDir, "packages/c/c.test.js", "import { expect, it } from 'vitest';\nit('c', () => { expect(1).toBe(2); });\n")
	wantMono(t, projDir, "3 files, 2 cached, 1 run")
}

// Each checkout is a directory of its own with no repository above it, so both have the same
// relative paths, as two clones do.
func TestVitestPathProjectsSecondCheckoutHits(t *testing.T) {
	source, err := filepath.Abs(filepath.Join("..", "..", "..", "testdata", fixtureDirName()))
	if err != nil {
		t.Fatal(err)
	}
	checkout := func() string {
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(root, "repo")
		copyFixtureTree(t, source, dir)
		for rel, content := range monoFiles() {
			writeProjectFile(t, dir, rel, content)
		}
		ageFixtureTree(t, dir)
		return dir
	}
	t.Setenv("TESTCACHE_DIR", t.TempDir())
	t.Setenv("TESTCACHE_CONFIG_DIR", t.TempDir())
	t.Setenv(cache.EnvRepoID, "example/mono")
	warmMono(t, checkout(), monoHit)
	wantMono(t, checkout(), monoHit)
}

func TestVitestWorkspaceFilesAreCached(t *testing.T) {
	if fixtureDirName() != "fixture-vitest3" {
		t.Skip("workspace files are a Vitest 3 feature")
	}
	workspace := "export default ['packages/*'];\n"
	cases := []struct {
		name  string
		files map[string]string
	}{
		{"discovered", map[string]string{monoConfigRel: "export default {};\n", "vitest.workspace.mjs": workspace}},
		{"named", map[string]string{monoConfigRel: "export default { test: { workspace: './named.mjs' } };\n", "named.mjs": workspace}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			projDir := setupMono(t, c.files)
			warmMono(t, projDir, monoHit)
			writeProjectFile(t, projDir, "packages/a/setup.js", "globalThis.fromSetup = 'no';\n")
			wantMono(t, projDir, monoOneRerun)
			writeProjectFile(t, projDir, "packages/a/setup.js", "globalThis.fromSetup = 'ready';\n")
			wantMono(t, projDir, monoHit)
			writeProjectFile(t, projDir, "packages/c/package.json", `{"name":"pkg-c","type":"module"}`)
			writeProjectFile(t, projDir, "packages/c/c.test.js", "import { expect, it } from 'vitest';\nit('c', () => { expect(1).toBe(2); });\n")
			wantMono(t, projDir, "3 files, 2 cached, 1 run")
		})
	}
}

// A package the workspace file starts to name must run.
func TestVitestWorkspaceFileEditRuns(t *testing.T) {
	if fixtureDirName() != "fixture-vitest3" {
		t.Skip("workspace files are a Vitest 3 feature")
	}
	projDir := setupMono(t, map[string]string{
		monoConfigRel:          "export default {};\n",
		"vitest.workspace.mjs": "export default ['packages/*'];\n",
		"more/c/package.json":  `{"name":"pkg-c","type":"module"}`,
		"more/c/c.test.js":     "import { expect, it } from 'vitest';\nit('c', () => { expect(1).toBe(2); });\n",
	})
	warmMono(t, projDir, monoHit)
	writeProjectFile(t, projDir, "vitest.workspace.mjs", "export default ['packages/*', 'more/*'];\n")
	wantMono(t, projDir, "3 files")
}

// A Vitest 3 workspace may name projects outside the directory the run starts in.
func TestVitestWorkspaceGlobOutsideTheRootMatchesPlain(t *testing.T) {
	projDir := setupFullFixtureCopy(t)
	key := "projects"
	if fixtureDirName() == "fixture-vitest3" {
		key = "workspace"
	}
	writeProjectFile(t, projDir, "app/mono.config.mjs", "export default { test: { "+key+": ['../other/*'] } };\n")
	writeProjectFile(t, projDir, "other/x/package.json", `{"name":"pkg-x","type":"module"}`)
	writeProjectFile(t, projDir, "other/x/x.test.js", "import { it } from 'vitest';\nit('x', () => {});\n")
	ageFixtureTree(t, projDir)
	app := filepath.Join(projDir, "app")
	args := []string{"--config", monoConfigRel}
	cmd := exec.Command(filepath.Join(projDir, "node_modules", ".bin", "vitest"), append([]string{"run"}, args...)...)
	cmd.Dir = app
	cmd.Env = append(os.Environ(), "TC_DISABLE=1", "NODE_OPTIONS=")
	plainOut, plainErr := cmd.CombinedOutput()
	for run := 1; run <= 2; run++ {
		code, out, errOut := runVitestFixture(t, app, false, args...)
		if (code == 0) != (plainErr == nil) {
			t.Fatalf("run %d: tc exit %d, plain vitest %v\ntc:\n%s%s\nplain:\n%s", run, code, plainErr, out, errOut, plainOut)
		}
	}
}
