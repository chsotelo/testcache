package vitest

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chsotelo/testcache/internal/cache"
)

func TestParseArgsRelated(t *testing.T) {
	p := ParseArgs([]string{"related", "--run", "--passWithNoTests", "src/a.ts", "src/b.css"})
	if !p.Related || p.BypassCache {
		t.Fatalf("related --run should be cacheable: %+v", p)
	}
	if strings.Join(p.RelatedSources, ",") != "src/a.ts,src/b.css" || len(p.Positionals) != 0 {
		t.Fatalf("sources must not become test filters: sources=%v positionals=%v", p.RelatedSources, p.Positionals)
	}
	if len(p.CacheableFlags) != 0 {
		t.Fatalf("--passWithNoTests must not key the cache: %v", p.CacheableFlags)
	}

	if !ParseArgs([]string{"related", "src/a.ts"}).BypassCache {
		t.Fatal("related without --run watches on a terminal and must be left to Vitest")
	}
	if ParseArgs([]string{"run", "related"}).Related {
		t.Fatal("a filter named related after run is a filter, not the subcommand")
	}
}

func TestRelatedSelection(t *testing.T) {
	repo := t.TempDir()
	proj := filepath.Join(repo, "web")
	hit := func(test string, deps []string, globDirs ...string) *targetState {
		v := &cache.DepVariant{Deps: deps}
		for _, d := range globDirs {
			v.Globs = append(v.Globs, cache.GlobDep{Glob: "./*.ts", BaseDir: d})
		}
		return &targetState{absPath: filepath.Join(proj, test), variant: v}
	}
	a := hit("tests/a.test.ts", []string{"web/src/a.ts"})
	b := hit("tests/b.test.ts", []string{"web/src/b.ts"}, "web/src/plugins")

	cases := []struct {
		name    string
		sources []string
		want    []string
	}{
		{"an executed file selects its test", []string{"src/a.ts"}, []string{a.absPath}},
		{"the test itself is a source", []string{"tests/b.test.ts"}, []string{b.absPath}},
		{"a file under an import.meta.glob base", []string{"src/plugins/x.ts"}, []string{b.absPath}},
		{"an absolute source", []string{filepath.Join(proj, "src", "b.ts")}, []string{b.absPath}},
		{"an unrelated file selects nothing", []string{"src/other.ts", "README.md"}, nil},
		{"package.json is a rerun trigger", []string{"package.json"}, []string{a.absPath, b.absPath}},
		{"a vite config is a rerun trigger", []string{"vite.config.ts"}, []string{a.absPath, b.absPath}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sel := newRelatedSelection(proj, tc.sources)
			var got []string
			for _, st := range sel.filter(repo, []*targetState{a, b}) {
				got = append(got, st.absPath)
			}
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestRelatedRerunTriggers(t *testing.T) {
	proj := filepath.Join(t.TempDir(), "web")
	cases := []struct {
		name     string
		triggers []string
		source   string
		all      bool
	}{
		{"unknown triggers", nil, "src/a.ts", true},
		{"no triggers", []string{}, "src/a.ts", false},
		{"an unmatched source", []string{"**/*.sql"}, "src/a.ts", false},
		{"a matched source", []string{"**/*.sql"}, "db/schema.sql", true},
		{"a source above the project", []string{"**/*.sql"}, "../db/schema.sql", true},
		{"a trailing globstar matches the file itself", []string{"**/schema.sql/**"}, "db/schema.sql", true},
		{"an absolute trigger", []string{filepath.ToSlash(filepath.Join(proj, "setup.ts"))}, "setup.ts", true},
		{"a negation is not translated", []string{"!**/*.md"}, "src/a.ts", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sel := newRelatedSelection(proj, []string{tc.source})
			sel.applyTriggers(proj, tc.triggers)
			if sel.all != tc.all {
				t.Fatalf("all = %v, want %v", sel.all, tc.all)
			}
		})
	}
}

// A custom forceRerunTriggers makes plain Vitest run every test: tc must select every test too.
func TestVitestRelatedCustomTriggerMatchesVitest(t *testing.T) {
	projDir, _ := setupFixtureCopy(t)
	// The pattern names the dot directory of the copy: "**" does not cross one in picomatch.
	writeFixtureFile(t, filepath.Join(projDir, "vitest.config.ts"), `import { defineConfig } from 'vitest/config';

export default defineConfig({
  test: { environment: 'node', forceRerunTriggers: ['**/.tmp-e2e-*/proj/*.trigger'] },
});
`)
	writeFixtureFile(t, filepath.Join(projDir, "schema.trigger"), "x\n")
	writeFixtureFile(t, filepath.Join(projDir, "notes.txt"), "x\n")
	plain := func(source string) string {
		cmd := exec.Command(filepath.Join(projDir, "node_modules", ".bin", "vitest"),
			"related", "--run", "--passWithNoTests", source)
		cmd.Dir = projDir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("plain vitest: %v\n%s", err, out)
		}
		return string(out)
	}
	for source, both := range map[string]bool{"schema.trigger": true, "notes.txt": false} {
		out := plain(source)
		if got := strings.Contains(out, "a.test.ts") && strings.Contains(out, "b.test.ts"); got != both {
			t.Fatalf("plain vitest related %s ran every test = %v, want %v\n%s", source, got, both, out)
		}
	}

	assertVitestSummary(t, projDir, "tc: 2 files, 0 cached, 2 run")
	related := func(source string) []string {
		return []string{"related", "--run", "--passWithNoTests", source}
	}
	assertVitestSummary(t, projDir, "tc: 2 files, 2 cached, 0 run", related("schema.trigger")...)
	assertVitestSummary(t, projDir, "tc: 0 files, 0 cached, 0 run", related("notes.txt")...)
}

func TestVitestRelatedEndToEnd(t *testing.T) {
	projDir, _ := setupFixtureCopy(t)
	related := func(sources ...string) []string {
		return append([]string{"related", "--run", "--passWithNoTests"}, sources...)
	}

	// Cold: Vitest picks a.test.ts out of the uncached files; b.test.ts neither runs nor is stored.
	out := assertVitestSummary(t, projDir, "tc: 1 file, 0 cached, 1 run", related("src/usedByA.ts")...)
	if strings.Contains(out, "b.test.ts") {
		t.Fatalf("b.test.ts does not import usedByA.ts and must not run:\n%s", out)
	}
	assertVitestSummary(t, projDir, "tc: 2 files, 1 cached, 1 run")

	// Warm: the cached pass is replayed, and entries stored by a plain run serve related runs.
	assertVitestSummary(t, projDir, "tc: 1 file, 1 cached, 0 run", related("src/usedByA.ts")...)
	assertVitestSummary(t, projDir, "tc: 1 file, 1 cached, 0 run", related("src/usedByB.ts")...)

	// a.test.ts loses its cached pass but is unrelated to usedByB.ts: Vitest gets it and skips it.
	writeFixtureFile(t, filepath.Join(projDir, "src", "usedByA.ts"),
		"export function add(a: number, b: number): number {\n  return b + a;\n}\n")
	out = assertVitestSummary(t, projDir, "tc: 1 file, 1 cached, 0 run", related("src/usedByB.ts")...)
	if strings.Contains(out, "a.test.ts") {
		t.Fatalf("a.test.ts is unrelated to usedByB.ts and must not run:\n%s", out)
	}
	assertVitestSummary(t, projDir, "tc: 1 file, 0 cached, 1 run", related("src/usedByA.ts")...)

	// A rerun trigger selects every test; no source and unrelated sources select none.
	assertVitestSummary(t, projDir, "tc: 2 files, 2 cached, 0 run", related("package.json")...)
	assertVitestSummary(t, projDir, "tc: 0 files, 0 cached, 0 run", related()...)
	assertVitestSummary(t, projDir, "tc: 0 files, 0 cached, 0 run", related("src/missing.css")...)
}
