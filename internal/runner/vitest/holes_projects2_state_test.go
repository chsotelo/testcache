package vitest

import (
	"strings"
	"testing"
)

// A project whose files are all cached loads no globalSetup: its inputs must not change.
func TestVitestProjectGlobalSetupPartialRunKeepsHits(t *testing.T) {
	projDir := setupRootedProjects(t, rootedCase{files: map[string]string{
		"projects/one/setup.ts":  "import { value } from './helper';\nexport default function () { if (value !== 1) throw new Error('setup'); }\n",
		"projects/one/helper.ts": "export const value = 1;\n",
		ownTestRel:               testSource("it('one', () => {});"),
	}})
	source := strings.Replace(rootedProjectsSource(""), "name: 'one', ", "name: 'one', globalSetup: ['./setup.ts'], ", 1)
	writeProjectFile(t, projDir, projectsConfigRel, source)
	warmRooted(t, projDir)
	writeProjectFile(t, projDir, "projects/two/own.test.ts", testSource("it('two again', () => {});"))
	for _, want := range []string{summaryOneRerun, summaryBothHit} {
		if code, out := runRooted(t, projDir); code != 0 || !strings.Contains(out, want) {
			t.Fatalf("code=%d want %q:\n%s", code, want, out)
		}
	}
}

// Plugins with config and resolve hooks, a globalSetup and a project .env: an unchanged tree
// hits on every repeat and in another checkout.
func TestVitestProjectsSecondCheckoutHits(t *testing.T) {
	pair := setupWorktreePair(t)
	config := "import { fileURLToPath } from 'node:url';\nimport alias from './alias.mjs';\n" +
		"const here = fileURLToPath(new URL('.', import.meta.url));\n" +
		"export default { test: { " + proj2ListKey() + ": [{ plugins: [alias(here, 'configResolved')]," +
		" test: { name: 'one', root: './app', globalSetup: ['./setup.js'] } }] } };\n"
	for _, dir := range []string{pair.main, pair.linked} {
		for rel, content := range map[string]string{
			"app/vitest.config.mjs": config,
			"app/alias.mjs":         aliasPluginSource,
			"app/alias.map.json":    aliasConfig("./v1/*"),
			"app/v1/mod.js":         "export default 1;\n",
			"app/.env":              "VITE_TC_X=one\n",
			"app/helper.js":         "export default 1;\n",
			"app/setup.js":          "import './helper.js';\nexport default () => {};\n",
			"app/a.test.js":         testSource("import v from '@alias/mod';\nit('alias', () => { expect(v).toBe(1); });"),
		} {
			writeProjectFile(t, dir, rel, content)
		}
	}
	args := []string{"--config", "app/vitest.config.mjs"}
	wants := []struct{ dir, summary string }{
		{pair.main, "1 file, 0 cached, 1 run"},
		{pair.main, "1 file, 1 cached"},
		{pair.main, "1 file, 1 cached"},
		{pair.linked, "1 file, 1 cached"},
		{pair.linked, "1 file, 1 cached"},
	}
	for i, want := range wants {
		if code, out := proj2TC(t, want.dir, args...); code != 0 || !strings.Contains(out, want.summary) {
			t.Fatalf("run %d: code=%d want %q:\n%s", i+1, code, want.summary, out)
		}
	}
}

// explain names the input that changed, not the lack of a current test list.
func TestVitestProjectsExplainNamesChangedInput(t *testing.T) {
	projDir := setupRootedProjects(t, rootedCase{files: map[string]string{
		"projects/one/.env": "VITE_TC_X=one\n", ownTestRel: envTest("VITE_TC_X", "'one'"),
	}})
	warmRooted(t, projDir)
	writeProjectFile(t, projDir, "projects/one/.env", "VITE_TC_X=two\n")
	named := false
	for _, e := range mustExplain(t, projDir, projectsConfigArgs()...) {
		if strings.Contains(e.Reason, "unique name") {
			t.Fatalf("wrong reason: %+v", e)
		}
		named = named || !e.Cached && strings.Contains(e.Reason, ".env")
	}
	if !named {
		t.Fatalf("explain names no .env change: %+v", mustExplain(t, projDir, projectsConfigArgs()...))
	}
}
