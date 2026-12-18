package vitest

import (
	"path/filepath"
	"strings"
	"testing"
)

const (
	messagesJSON = `{"menu.title":"Menu","menu.close":"Close","nested":{"deep":"D","other":"O"},"count":3}`
	bothCached   = "tc: 2 files, 2 cached, 0 run"
	oneRun       = "tc: 2 files, 1 cached, 1 run"
)

// setupMessages gives a.test.ts the given body and b.test.ts a read of "menu.close". Both
// import the same JSON file, listed in trackJson.
func setupMessages(t *testing.T, bodyOfA string) (projDir string, write func(string)) {
	t.Helper()
	projDir, _ = setupFixtureCopy(t)
	messages := filepath.Join(projDir, "src", "messages.json")
	write = func(content string) { writeFixtureFile(t, messages, content) }
	write(messagesJSON)
	writeFixtureFile(t, filepath.Join(projDir, "testcache.json"), `{"trackJson":["src/*.json"]}`)
	writeFixtureFile(t, filepath.Join(projDir, "tests", "a.test.ts"),
		"import { expect, it } from 'vitest';\nimport m from '../src/messages.json';\nit('a', () => {\n"+bodyOfA+"\n});\n")
	writeFixtureFile(t, filepath.Join(projDir, "tests", "b.test.ts"),
		"import { expect, it } from 'vitest';\nimport m from '../src/messages.json';\nit('b', () => { expect(m['menu.close']).toBe('Close'); });\n")
	assertVitestSummary(t, projDir, "tc: 2 files, 0 cached, 2 run")
	assertVitestSummary(t, projDir, bothCached)
	return projDir, write
}

func TestVitestTrackJSONFollowsKeys(t *testing.T) {
	projDir, write := setupMessages(t, "expect(m['menu.title']).toBeTypeOf('string');")

	write(strings.Replace(messagesJSON, "{", `{"brand.new":"text",`, 1))
	assertVitestSummary(t, projDir, bothCached)

	write(strings.Replace(messagesJSON, `"Menu"`, `"Main menu"`, 1))
	assertVitestSummary(t, projDir, oneRun)

	write(strings.Replace(messagesJSON, `"Close"`, `"Shut"`, 1))
	code, out, _ := runVitestFixture(t, projDir, false)
	if code == 0 || !strings.Contains(out, "1 failed") {
		t.Fatalf("a changed key must run the test that reads it, and fail it:\n%s", out)
	}
}

// Whatever a test can learn from the file must bring it back when that changes.
func TestVitestTrackJSONSeesEveryKindOfRead(t *testing.T) {
	added := strings.Replace(messagesJSON, "{", `{"brand.new":"text",`, 1)
	deeper := strings.Replace(messagesJSON, `"D"`, `"DD"`, 1)
	cases := map[string]struct{ body, changed string }{
		"Object.keys":    {"expect(Object.keys(m).length).toBeGreaterThan(1);", added},
		"spread":         {"expect({ ...m }['menu.title']).toBeTruthy();", added},
		"for in":         {"let n = 0; for (const k in m) n++; expect(n).toBeGreaterThan(1);", added},
		"JSON.stringify": {"expect(JSON.stringify(m)).toContain('menu');", added},
		"toEqual":        {"expect({ ...m }).toEqual(m);", added},
		"absent key":     {"expect(typeof m['brand.new']).toMatch(/undefined|string/);", added},
		"in operator":    {"expect(typeof ('brand.new' in m)).toBe('boolean');", added},
		"destructuring":  {"const { nested } = m; expect(nested.deep).toBeTruthy();", deeper},
		"another proxy":  {"const w = new Proxy(m, {}); expect(w.nested.deep).toBeTruthy();", deeper},
		"frozen":         {"Object.freeze(m); expect(m.nested.deep).toBeTruthy();", deeper},
		"raw import":     {"return import('../src/messages.json?raw').then((x) => expect(x.default).toContain('menu'));", added},
		"file read":      {"return import('node:fs').then((fs) => expect(fs.readFileSync('src/messages.json', 'utf8')).toContain('menu'));", added},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			projDir, write := setupMessages(t, tc.body)
			write(tc.changed)
			assertVitestSummary(t, projDir, oneRun)
		})
	}
}

// Vite also exports each top-level key whose name allows it, and those are read when the file
// loads: every test that imports the file depends on their values. Nested keys stay apart.
func TestVitestTrackJSONNamedExportsCountForEveryImporter(t *testing.T) {
	projDir, write := setupMessages(t, "expect(m.nested).toBeTruthy();")
	write(strings.Replace(messagesJSON, `"D"`, `"DD"`, 1))
	assertVitestSummary(t, projDir, bothCached)
	write(strings.Replace(messagesJSON, "3", "4", 1))
	assertVitestSummary(t, projDir, "tc: 2 files, 0 cached, 2 run")
	write(strings.Replace(messagesJSON, `{"deep":"D","other":"O"}`, `"text"`, 1))
	assertVitestSummary(t, projDir, "tc: 2 files, 0 cached, 2 run")
}

// A plugin that turns the JSON into something else keeps it, and the file counts as a whole.
func TestVitestTrackJSONLeavesOtherTransformsAlone(t *testing.T) {
	projDir, _ := setupFixtureCopy(t)
	messages := filepath.Join(projDir, "src", "messages.json")
	writeFixtureFile(t, messages, messagesJSON)
	writeFixtureFile(t, filepath.Join(projDir, "testcache.json"), `{"trackJson":["src/*.json"]}`)
	writeFixtureFile(t, filepath.Join(projDir, "vitest.config.ts"), `import { defineConfig } from 'vitest/config';
export default defineConfig({ plugins: [{ name: 'compile', enforce: 'post', transform(code, id) {
  if (id.endsWith('messages.json')) return { code: "export default { compiled: () => 'yes' };", map: null };
} }] });
`)
	writeFixtureFile(t, filepath.Join(projDir, "tests", "a.test.ts"),
		"import { expect, it } from 'vitest';\nimport m from '../src/messages.json';\nit('a', () => { expect((m as any).compiled()).toBe('yes'); });\n")
	assertVitestSummary(t, projDir, "tc: 2 files, 0 cached, 2 run")
	assertVitestSummary(t, projDir, bothCached)
	writeFixtureFile(t, messages, strings.Replace(messagesJSON, "3", "4", 1))
	assertVitestSummary(t, projDir, oneRun)
}
