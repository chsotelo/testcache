package vitest

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chsotelo/testcache/internal/runner"
)

const (
	summaryBothHit  = "2 files, 2 cached, 0 run"
	summaryOneRerun = "2 files, 1 cached, 1 run"
	ownTestRel      = "projects/one/own.test.ts"
)

func testSource(body string) string {
	return "import { expect, it } from 'vitest';\n" + body + "\n"
}

func envTest(key, want string) string {
	return testSource("it('env', () => { expect(import.meta.env." + key + ").toBe(" + want + "); });")
}

// rootedProjectsSource declares two inline projects that each have a root of their own.
// extra is spliced into project one, beside its "root".
func rootedProjectsSource(extra string) string {
	list := "projects"
	if strings.HasPrefix(fixtureDirName(), "fixture-vitest3") {
		list = "workspace"
	}
	test := "name: 'one', include: ['**/*.test.ts']"
	if strings.Contains(extra, "test_css: true,") {
		extra, test = strings.Replace(extra, "test_css: true,", "", 1), test+", css: true"
	}
	return `import fs from 'node:fs';
import { defineConfig } from 'vitest/config';
export default defineConfig({
  test: {
    ` + list + `: [
      { root: './projects/one', ` + extra + ` test: { ` + test + ` } },
      { root: './projects/two', test: { name: 'two', include: ['**/*.test.ts'] } },
    ],
  },
});
`
}

type rootedCase struct {
	extra string
	files map[string]string
}

func setupRootedProjects(t *testing.T, c rootedCase) string {
	t.Helper()
	projDir := setupFullFixtureCopy(t)
	writeProjectFile(t, projDir, projectsConfigRel, rootedProjectsSource(c.extra))
	writeProjectFile(t, projDir, "projects/two/own.test.ts", testSource("it('two', () => { expect(2).toBe(2); });"))
	for rel, content := range c.files {
		writeProjectFile(t, projDir, rel, content)
	}
	return projDir
}

func runRooted(t *testing.T, projDir string, extra ...string) (int, string) {
	t.Helper()
	code, out, errOut := runVitestFixture(t, projDir, false, projectsConfigArgs(extra...)...)
	return code, out + errOut
}

func warmRooted(t *testing.T, projDir string) {
	t.Helper()
	if code, out := runRooted(t, projDir); code != 0 {
		t.Fatalf("cold run failed:\n%s", out)
	}
	for run := 2; run <= 3; run++ {
		if code, out := runRooted(t, projDir); code != 0 || !strings.Contains(out, summaryBothHit) {
			t.Fatalf("run %d with nothing changed, code=%d, want %q:\n%s", run, code, summaryBothHit, out)
		}
	}
}

// assertFailsLikePlain expects plain Vitest to fail now, tc to fail too, and the summary to
// show which projects ran again.
func assertFailsLikePlain(t *testing.T, projDir, summary string) {
	t.Helper()
	plainCode, _ := plainVitestProjects(t, projDir)
	if plainCode == 0 {
		t.Fatalf("plain vitest still passes: the case proves nothing")
	}
	code, out := runRooted(t, projDir)
	if code == 0 {
		t.Fatalf("false pass: plain vitest fails and tc exits 0:\n%s", out)
	}
	if !strings.Contains(out, summary) {
		t.Fatalf("want %q:\n%s", summary, out)
	}
}

type projectInputCase struct {
	name string
	rootedCase
	// change maps a file to its new content; "" deletes it.
	change map[string]string
	// reachesBoth marks a file above both project roots, which re-runs both.
	reachesBoth bool
}

func (c projectInputCase) run(t *testing.T) {
	projDir := setupRootedProjects(t, c.rootedCase)
	warmRooted(t, projDir)
	for rel, content := range c.change {
		if content != "" {
			writeProjectFile(t, projDir, rel, content)
			continue
		}
		if err := os.Remove(filepath.Join(projDir, filepath.FromSlash(rel))); err != nil {
			t.Fatal(err)
		}
	}
	summary := summaryOneRerun
	if c.reachesBoth {
		summary = "2 files, 0 cached, 2 run"
	}
	assertFailsLikePlain(t, projDir, summary)
}

func envCase(name, extra, envRel string) projectInputCase {
	return projectInputCase{
		name: name,
		rootedCase: rootedCase{extra: extra, files: map[string]string{
			envRel: "VITE_TC_X=one\n", ownTestRel: envTest("VITE_TC_X", "'one'"),
		}},
		change: map[string]string{envRel: "VITE_TC_X=two\n"},
	}
}

func TestVitestProjectEnvFileInvalidates(t *testing.T) {
	absent := envTest("VITE_TC_X", "undefined")
	present := envTest("VITE_TC_X", "'one'")
	cases := []projectInputCase{
		envCase("dotenv", "", "projects/one/.env"),
		envCase("dotenv mode", "", "projects/one/.env.test"),
		envCase("dotenv local", "", "projects/one/.env.local"),
		envCase("own envDir", "envDir: './envs',", "projects/one/envs/.env"),
		envCase("own envDir mode", "envDir: './envs',", "projects/one/envs/.env.test"),
		{
			name:       "created later",
			rootedCase: rootedCase{files: map[string]string{ownTestRel: absent}},
			change:     map[string]string{"projects/one/.env.test": "VITE_TC_X=two\n"},
		},
		{
			name:       "created later in envDir",
			rootedCase: rootedCase{extra: "envDir: './envs',", files: map[string]string{ownTestRel: absent}},
			change:     map[string]string{"projects/one/envs/.env": "VITE_TC_X=two\n"},
		},
		{
			name:       "deleted",
			rootedCase: rootedCase{files: map[string]string{ownTestRel: present, "projects/one/.env": "VITE_TC_X=one\n"}},
			change:     map[string]string{"projects/one/.env": ""},
		},
	}
	for _, c := range cases {
		t.Run(c.name, c.run)
	}
}

const fieldsTest = `class Base { seen?: number; set x(v: number) { this.seen = v; } }
class Sub extends Base { x = 1; }
it('class fields', () => { expect(new Sub().seen).toBeUndefined(); });`

func tsconfigCase(name, rel string) projectInputCase {
	config := func(define string) string {
		return "{\"compilerOptions\":{\"useDefineForClassFields\":" + define + "}}\n"
	}
	return projectInputCase{
		name:       name,
		rootedCase: rootedCase{files: map[string]string{ownTestRel: testSource(fieldsTest), rel: config("true")}},
		change:     map[string]string{rel: config("false")},
	}
}

func importsCase(name, pkgDir string) projectInputCase {
	manifest := func(target string) string {
		return "{\"type\":\"module\",\"imports\":{\"#v\":\"./" + target + ".js\"}}\n"
	}
	return projectInputCase{
		name: name,
		rootedCase: rootedCase{files: map[string]string{
			pkgDir + "/package.json": manifest("a"),
			pkgDir + "/a.js":         "export default 'a';\n",
			pkgDir + "/b.js":         "export default 'b';\n",
			ownTestRel:               testSource("import v from '#v';\nit('imports', () => { expect(v).toBe('a'); });"),
		}},
		change: map[string]string{pkgDir + "/package.json": manifest("b")},
	}
}

func postcssCase(name, rel string) projectInputCase {
	config := func(class string) string {
		return "module.exports = { plugins: [{ postcssPlugin: 'tc', Once(root) { root.append('." + class + " {}'); } }] };\n"
	}
	return projectInputCase{
		name: name,
		rootedCase: rootedCase{files: map[string]string{
			"projects/one/s.css": ".x { color: red; }\n",
			rel:                  config("tc-a"),
			ownTestRel: testSource("import css from './s.css?inline';\n" +
				"it('css', () => { expect(css).toContain('tc-a'); });"),
		}},
		change: map[string]string{rel: config("tc-b")},
	}
}

func TestVitestProjectRootConfigFilesInvalidate(t *testing.T) {
	css := func(c projectInputCase) projectInputCase {
		// Vitest processes CSS only when asked to.
		c.extra = "test_css: true,"
		return c
	}
	above := func(c projectInputCase) projectInputCase {
		c.reachesBoth = true
		return c
	}
	cases := []projectInputCase{
		tsconfigCase("tsconfig in root", "projects/one/tsconfig.json"),
		above(tsconfigCase("tsconfig between", "projects/tsconfig.json")),
		importsCase("package.json in root", "projects/one"),
		css(postcssCase("postcss in root", "projects/one/postcss.config.cjs")),
	}
	for _, c := range cases {
		t.Run(c.name, c.run)
	}
}

// midRunEditSource makes a Vite plugin act while the run is under way, after Vite read the
// env files and before the pass is stored: once, when the flag file exists.
func midRunEditSource(action string) string {
	return "plugins: [{ name: 'tc-mid-run', transform(code, id) { if (id.endsWith('own.test.ts') && fs.existsSync('flag')) { fs.rmSync('flag'); " +
		action + " } } }],"
}

func TestVitestProjectInputChangedDuringRunIsNotStored(t *testing.T) {
	edits := []struct{ name, envRel, action string }{
		{"project env edited", "projects/one/.env", "fs.writeFileSync('projects/one/.env', 'VITE_TC_X=two\\n');"},
		{"project env deleted", "projects/one/.env", "fs.rmSync('projects/one/.env');"},
		{"root env deleted", ".env", "fs.rmSync('.env');"},
	}
	for _, e := range edits {
		for _, known := range []bool{false, true} {
			name := e.name + map[bool]string{false: " on first run", true: " on a later run"}[known]
			t.Run(name, func(t *testing.T) {
				assertMidRunNotStored(t, midRunCase{envRel: e.envRel, action: e.action, known: known})
			})
		}
	}
}

type midRunCase struct {
	envRel, action string
	// known runs once before, so tc knows the projects when the watched run starts.
	known bool
}

func assertMidRunNotStored(t *testing.T, c midRunCase) {
	t.Helper()
	extra := midRunEditSource(c.action)
	test := envTest("VITE_TC_X", "'one'")
	if c.envRel == ".env" {
		// The root's env files reach a project only through envDir.
		extra += " envDir: '../..',"
	}
	projDir := setupRootedProjects(t, rootedCase{extra: extra, files: map[string]string{
		c.envRel: "VITE_TC_X=one\n", ownTestRel: test,
	}})
	if c.known {
		if code, out := runRooted(t, projDir); code != 0 {
			t.Fatalf("cold run failed:\n%s", out)
		}
		writeProjectFile(t, projDir, ownTestRel, test+"export const again = 1;\n")
	}
	writeProjectFile(t, projDir, "flag", "")
	if code, out := runRooted(t, projDir); code != 0 {
		t.Fatalf("the run that sees the old value must pass:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(projDir, "flag")); err == nil {
		t.Fatal("the plugin did not act")
	}
	plainCode, _ := plainVitestProjects(t, projDir)
	if plainCode == 0 {
		t.Fatalf("plain vitest still passes: the case proves nothing")
	}
	if code, out := runRooted(t, projDir); code == 0 {
		t.Fatalf("false pass stored under content the test did not see:\n%s", out)
	}
}

// Every command must key a (project, file) pair the same way.
func TestVitestRootedProjectsKeyAlikeEverywhere(t *testing.T) {
	projDir := setupRootedProjects(t, rootedCase{files: map[string]string{
		"projects/one/.env": "VITE_TC_X=one\n", ownTestRel: envTest("VITE_TC_X", "'one'"),
	}})
	warmRooted(t, projDir)
	for _, e := range mustExplain(t, projDir, projectsConfigArgs()...) {
		if !e.Cached {
			t.Fatalf("explain misses a warm pair: %+v", e)
		}
	}
	for _, filter := range []string{"one", "two"} {
		if code, out := runRooted(t, projDir, "--project", filter); code != 0 || !strings.Contains(out, "1 file, 1 cached") {
			t.Fatalf("--project %s: code=%d\n%s", filter, code, out)
		}
	}
	for _, shard := range []string{"--shard=1/2", "--shard=2/2"} {
		if code, out := runRooted(t, projDir, shard); code != 0 || !strings.Contains(out, "1 file, 1 cached") {
			t.Fatalf("%s: code=%d\n%s", shard, code, out)
		}
	}
	if code, out := runRooted(t, projDir); code != 0 || !strings.Contains(out, summaryBothHit) {
		t.Fatalf("after filtered and sharded runs: code=%d\n%s", code, out)
	}
	related := append([]string{"related", "--run", ownTestRel}, projectsConfigArgs()...)
	_, out, errOut := runVitestFixture(t, projDir, false, related...)
	if !strings.Contains(out, "1 file, 1 cached") {
		t.Fatalf("related must hit:\n%s%s", out, errOut)
	}
	var buf strings.Builder
	rep, code, err := New().Verify(context.Background(), runner.RunOptions{
		WorkDir: projDir, Args: projectsConfigArgs(), NoCache: true, Stdout: &buf, Stderr: &buf,
	})
	if err != nil || code != 0 || len(rep.StaleFiles) != 0 {
		t.Fatalf("verify: code=%d err=%v report=%+v\n%s", code, err, rep, buf.String())
	}

	writeProjectFile(t, projDir, "projects/one/.env", "VITE_TC_X=two\n")
	// The edit leaves explain without a test list, so it may not name the pair; it must not
	// report project one as cached.
	for _, e := range mustExplain(t, projDir, projectsConfigArgs()...) {
		if e.Cached && !strings.HasPrefix(e.Path, "[two]") {
			t.Fatalf("explain reports a stale pair as cached: %+v", e)
		}
	}
	if code, out := runRooted(t, projDir); code == 0 || !strings.Contains(out, summaryOneRerun) {
		t.Fatalf("after project one's env edit: code=%d\n%s", code, out)
	}
}

// A config without projects may point its root somewhere else.
func TestVitestConfigRootElsewhereInputsInvalidate(t *testing.T) {
	const cfgRel = "rooted/rooted.config.ts"
	forms := map[string]string{
		"vite root": "export default { root: './rooted/app' };\n",
		"test root": "export default { test: { root: './rooted/app' } };\n",
	}
	inputs := map[string]struct{ rel, before, after, test string }{
		"env": {"rooted/app/.env.test", "VITE_TC_X=one\n", "VITE_TC_X=two\n", envTest("VITE_TC_X", "'one'")},
		"tsconfig": {
			"rooted/app/tsconfig.json",
			"{\"compilerOptions\":{\"useDefineForClassFields\":true}}\n",
			"{\"compilerOptions\":{\"useDefineForClassFields\":false}}\n",
			testSource(fieldsTest),
		},
	}
	for form, source := range forms {
		for name, in := range inputs {
			t.Run(form+" "+name, func(t *testing.T) {
				projDir := setupFullFixtureCopy(t)
				writeProjectFile(t, projDir, cfgRel, source)
				writeProjectFile(t, projDir, in.rel, in.before)
				writeProjectFile(t, projDir, "rooted/app/own.test.ts", in.test)
				args := []string{"--config", cfgRel}
				for _, want := range []string{"1 file, 0 cached, 1 run", "1 file, 1 cached, 0 run", "1 file, 1 cached, 0 run"} {
					if code, out, errOut := runVitestFixture(t, projDir, false, args...); code != 0 || !strings.Contains(out, want) {
						t.Fatalf("code=%d want %q:\n%s%s", code, want, out, errOut)
					}
				}
				writeProjectFile(t, projDir, in.rel, in.after)
				plain, _, _ := runVitestFixture(t, projDir, true, args...)
				if plain == 0 {
					t.Fatalf("plain vitest still passes: the case proves nothing")
				}
				if code, out, _ := runVitestFixture(t, projDir, false, args...); code == 0 {
					t.Fatalf("false pass:\n%s", out)
				}
			})
		}
	}
}

// An inline project without a name still has a root of its own.
func TestVitestUnnamedProjectEnvFileInvalidates(t *testing.T) {
	projDir := setupFullFixtureCopy(t)
	source := strings.Replace(rootedProjectsSource(""), "name: 'one', ", "", 1)
	writeProjectFile(t, projDir, projectsConfigRel, source)
	writeProjectFile(t, projDir, "projects/two/own.test.ts", testSource("it('two', () => { expect(2).toBe(2); });"))
	writeProjectFile(t, projDir, "projects/one/.env", "VITE_TC_X=one\n")
	writeProjectFile(t, projDir, ownTestRel, envTest("VITE_TC_X", "'one'"))
	runRooted(t, projDir)
	runRooted(t, projDir)
	writeProjectFile(t, projDir, "projects/one/.env", "VITE_TC_X=two\n")
	if plain, _ := plainVitestProjects(t, projDir); plain == 0 {
		t.Fatalf("plain vitest still passes: the case proves nothing")
	}
	if code, out := runRooted(t, projDir); code == 0 {
		t.Fatalf("false pass:\n%s", out)
	}
}
