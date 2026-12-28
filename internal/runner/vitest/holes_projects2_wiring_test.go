package vitest

import (
	"strings"
	"testing"
)

const (
	sideEffectOn  = "(globalThis as any).tcOn = true;\n"
	sideEffectOff = "(globalThis as any).tcOn = false;\n"
)

func sideEffectTest() string {
	return testSource("import './side-effect';\nit('side effect', () => { expect((globalThis as any).tcOn).toBe(true); });")
}

func projectsSource(entries string) string {
	return "import { defineConfig } from 'vitest/config';\nexport default defineConfig({ test: { " +
		proj2ListKey() + ": [" + entries + "] } });\n"
}

// Two projects of one name: Vitest refuses the config itself, so tc must fail too.
func TestVitestProjectsDuplicateNames(t *testing.T) {
	projDir := setupRootedProjects(t, rootedCase{files: map[string]string{ownTestRel: testSource("it('one', () => {});")}})
	warmRooted(t, projDir)
	writeProjectFile(t, projDir, projectsConfigRel, strings.Replace(rootedProjectsSource(""), "name: 'two'", "name: 'one'", 1))
	plain, _ := proj2Plain(t, projDir, "--config", projectsConfigRel)
	code, out := runRooted(t, projDir)
	t.Logf("plain=%d tc=%d\n%s", plain, code, proj2Tail(out, 6))
	if plain != 0 && code == 0 {
		t.Fatalf("false pass:\n%s", out)
	}
}

// Projects with extends: true and a root each must each look for __mocks__ and root-relative
// globs under their own root.
func TestVitestProjectsExtendsOwnRoot(t *testing.T) {
	config := "import { defineConfig } from 'vitest/config';\nexport default defineConfig({ test: { " + proj2ListKey() + `: [
  { extends: true, test: { name: 'a', root: './ext/packages/a' } },
  { extends: true, test: { name: 'b', root: './ext/packages/b' } },
] } });
`
	files := map[string]string{
		"ext/ext.config.ts":           config,
		"ext/packages/a/mods/x.ts":    "export default 1;\n",
		"ext/packages/a/a.test.ts":    testSource("import path from 'node:path';\nimport { vi } from 'vitest';\nvi.mock('node:path');\nit('mocked', () => { expect(path.join).toBeDefined(); });"),
		"ext/packages/a/g.test.ts":    testSource("const m = import.meta.glob('/mods/*.ts');\nit('glob', () => { expect(Object.keys(m).length).toBe(1); });"),
		"ext/packages/b/b.test.ts":    testSource("it('b', () => {});"),
		"ext/packages/a/package.json": "{\"type\":\"module\"}\n",
	}
	cases := map[string]map[string]string{
		"mocks dir": {"ext/packages/a/__mocks__/path.ts": "throw new Error('mock file');\n"},
		"root glob": {"ext/packages/a/mods/y.ts": "export default 2;\n"},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			proj2Case{args: []string{"--config", "ext/ext.config.ts"}, files: files, change: change}.run(t)
		})
	}
}

// wiredProject is a way of declaring a project that tc does not rewrite itself.
type wiredProject struct {
	files map[string]string
	only  string
}

func wiredProjects() map[string]wiredProject {
	plainConfig := "export default {};\n"
	inject := `import { defineConfig } from 'vitest/config';
export default defineConfig({
  plugins: [{ name: 'tc-inject', async configureVitest({ project, injectTestProjects }) {
    if (!project.name) await injectTestProjects({ test: { name: 'w', root: './pk/w', include: ['*.test.ts'] } });
  } }],
  test: { include: ['root.test.ts'] },
});
`
	injectExtends := strings.Replace(inject, "({ test:", "({ extends: true, test:", 1)
	root := testSource("it('root', () => {});")
	return map[string]wiredProject{
		"glob directory": {files: map[string]string{"ws/vitest.config.ts": projectsSource("'pk/*'")}},
		"config file": {files: map[string]string{
			"ws/vitest.config.ts": projectsSource("'pk/*/vitest.config.ts'"), "ws/pk/w/vitest.config.ts": plainConfig,
		}},
		"injected":          {files: map[string]string{"ws/vitest.config.ts": inject, "ws/root.test.ts": root}},
		"injected extended": {files: map[string]string{"ws/vitest.config.ts": injectExtends, "ws/root.test.ts": root}},
		"workspace file": {only: "fixture-vitest3", files: map[string]string{
			"ws/vitest.config.ts":    plainConfig,
			"ws/vitest.workspace.ts": "export default [{ extends: './vitest.config.ts', test: { name: 'w', root: './pk/w' } }];\n",
		}},
		"workspace glob": {only: "fixture-vitest3", files: map[string]string{
			"ws/vitest.config.ts": plainConfig, "ws/vitest.workspace.ts": "export default ['pk/*'];\n",
		}},
	}
}

func TestVitestProjectsNotRewrittenTrackSource(t *testing.T) {
	changes := map[string]map[string]string{
		"side effect": {"pk/w/side-effect.ts": sideEffectOff},
		"glob":        {"pk/w/mods/y.ts": "export default 2;\n"},
	}
	for name, p := range wiredProjects() {
		if p.only != "" && p.only != fixtureDirName() {
			continue
		}
		p.files["ws/package.json"] = "{\"type\":\"module\"}\n"
		p.files["ws/pk/w/side-effect.ts"] = sideEffectOn
		p.files["ws/pk/w/a.test.ts"] = sideEffectTest()
		p.files["ws/pk/w/mods/x.ts"] = "export default 1;\n"
		p.files["ws/pk/w/g.test.ts"] = testSource("const m = import.meta.glob('./mods/*.ts');\nit('glob', () => { expect(Object.keys(m).length).toBe(1); });")
		for what, change := range changes {
			t.Run(name+" "+what, func(t *testing.T) {
				proj2Case{dir: "ws", files: p.files, change: change}.run(t)
			})
		}
	}
}

// A project's globalSetup and what it imports are loaded by the main process.
func TestVitestProjectGlobalSetupImports(t *testing.T) {
	proj2Case{
		args: []string{"--config", "gs/gs.config.ts"},
		files: map[string]string{
			"gs/gs.config.ts":     projectsSource("{ test: { name: 'g', root: './gs/app', globalSetup: ['./setup.ts'] } }"),
			"gs/app/setup.ts":     "import { value } from './helper';\nexport default function () { if (value !== 1) throw new Error('setup'); }\n",
			"gs/app/helper.ts":    "export const value = 1;\n",
			"gs/app/a.test.ts":    testSource("it('a', () => {});"),
			"gs/app/package.json": "{\"type\":\"module\"}\n",
		},
		change: map[string]string{"gs/app/helper.ts": "export const value = 2;\n"},
	}.run(t)
}
