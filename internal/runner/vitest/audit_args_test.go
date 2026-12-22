package vitest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A value given to any spelling of an option must never turn into a test filter.
func TestParseArgsNeverTreatsAnOptionValueAsAFilter(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"run", "--sequence.seed", "2"},
		{"run", "--poolOptions.threads.maxThreads", "2"},
		{"run", "--test-name-pattern", "b"},
		{"run", "--testNamePattern=b"},
		{"run", "--max-workers", "2"},
		{"run", "--hook-timeout", "5"},
		{"run", "-t", "b"},
	} {
		p := ParseArgs(args)
		if p.BypassCache || len(p.Positionals) != 0 {
			t.Errorf("%v: bypass=%v filters=%v", args, p.BypassCache, p.Positionals)
		}
	}
	if key := ParseArgs([]string{"run", "--test-name-pattern", "b"}).CacheableFlags; len(key) != 1 || key[0] != "--test-name-pattern=b" {
		t.Errorf("a kebab-case option must key the cache with its value: %v", key)
	}
}

func TestParseArgsSendsWhatItDoesNotModelToVitest(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"run", "--coverage.enabled"},
		{"run", "--coverage.enabled=true"},
		{"run", "--coverage.include", "src/**"},
		{"run", "--typecheck.enabled"},
		{"run", "--browser.enabled"},
		{"run", "--update=new"},
		{"run", "--notAnOption", "value"},
		{"run", "--Root", "x"},
		{"run", "-wu"},
		{"run", "--root="},
		{"run", "--globals", "--globals"},
		{"run", "--no-isolate"},
		{"run", "--poolOptions.forks.isolate=false"},
		{"run", "a.test.ts:3", "b.test.ts"},
		{"dev", "tests/a"},
		{"--run=false"},
		{"--reporter=dot", "watch"},
	} {
		if p := ParseArgs(args); !p.BypassCache || p.BypassReason == "" {
			t.Errorf("%v must go to plain Vitest with a reason", args)
		}
	}
	for _, args := range [][]string{
		{"run", "--coverage=false"},
		{"run", "--coverage.enabled=false"},
		{"run", "--coverage", "false"},
		{"run", "--watch=false"},
		{"run", "--no-color", "--silent", "--passWithNoTests"},
	} {
		if p := ParseArgs(args); p.BypassCache || len(p.Positionals) != 0 {
			t.Errorf("%v must stay cached: %+v", args, p)
		}
	}
}

func TestParseArgsFindsTheSubcommandAfterOptions(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"--mode", "test", "run"}, {"--reporter=dot", "run"}, {"--globals", "run"},
	} {
		if p := ParseArgs(args); p.BypassCache || !p.SawRun || len(p.Positionals) != 0 {
			t.Errorf("%v: %+v", args, p)
		}
	}
}

func TestParseArgsChecksTheOptionAgainstTheVitestVersion(t *testing.T) {
	t.Parallel()
	p := ParseArgs([]string{"run", "-p", "unit"})
	if p.supports("4.1.11") || !p.supports("5.1.1") {
		t.Fatal("-p exists from Vitest 5 only")
	}
	if p := ParseArgs([]string{"run", "--poolOptions.forks.singleFork"}); !p.supports("3.2.7") || p.supports("4.1.11") {
		t.Fatal("poolOptions is a Vitest 3 option")
	}
}

func TestParseArgsNeedsEveryResultForReportFiles(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"run", "--reporter=junit", "--outputFile=o.xml"},
		{"run", "--outputFile.json=o.json"},
		{"run", "--reporter", "json"},
		{"run", "--reporter=./my-reporter.js"},
		{"run", "--reporter=default", "--reporter=blob"},
	} {
		if p := ParseArgs(args); p.BypassCache || !p.FullReport {
			t.Errorf("%v writes a report that must list every file: %+v", args, p)
		}
	}
	if p := ParseArgs([]string{"run", "--reporter=verbose"}); p.FullReport {
		t.Error("a console reporter is served from the cache")
	}
}

func TestVitestWouldWatchOnATerminalOnly(t *testing.T) {
	for _, name := range append([]string{"CI"}, agentEnvVars...) {
		t.Setenv(name, "")
	}
	terminal := false
	previous := stdinIsTerminal
	stdinIsTerminal = func() bool { return terminal }
	t.Cleanup(func() { stdinIsTerminal = previous })

	dir := t.TempDir()
	watches := func(args ...string) bool { return vitestWouldWatch(ParseArgs(args), dir) }
	if watches() {
		t.Fatal("without a terminal Vitest runs once")
	}
	terminal = true
	if !watches() || !watches("tests/a") {
		t.Fatal("bare vitest on a terminal watches")
	}
	if watches("run") || watches("--run") || watches("--watch=false") || watches("--no-watch") {
		t.Fatal("run, --run and --watch=false run once")
	}
	t.Setenv("CI", "true")
	if watches() {
		t.Fatal("CI runs once")
	}
}

func TestRequestedVitestIsForeignWhenItIsNotTheProjects(t *testing.T) {
	projDir, _ := setupFixtureCopy(t)
	own := filepath.Join(projDir, "node_modules", "vitest", "vitest.mjs")
	other := filepath.Join(t.TempDir(), "vitest.mjs")
	if err := os.WriteFile(other, []byte("console.log('OTHER', process.argv.slice(2).join(' ')); process.exit(7)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(envVitestEntry, own)
	if _, foreign := requestedVitest(projDir, ""); foreign {
		t.Fatal("the project's own vitest is not foreign")
	}
	t.Setenv(envVitestEntry, other)
	code, out, _ := runVitestFixture(t, projDir, false, "run", "tests/a.test.ts")
	if code != 7 || !strings.Contains(out, "OTHER run tests/a.test.ts") {
		t.Fatalf("the launched vitest must run, with its exit code: %d %s", code, out)
	}
	code, out, _ = runVitestFixture(t, t.TempDir(), false, "run")
	if code != 7 || !strings.Contains(out, "OTHER run") {
		t.Fatalf("a project without vitest runs the launched one: %d %s", code, out)
	}
}

func TestCompileGlobMatchesWhatPicomatchDoes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		pattern, path string
		want          bool
	}{
		{"**/*.{test,spec}.?(c|m)[jt]s?(x)", "/r/a.test.ts", true},
		{"**/*.{test,spec}.?(c|m)[jt]s?(x)", "/r/x/y/a.spec.mjsx", true},
		{"**/*.{test,spec}.?(c|m)[jt]s?(x)", "/r/a.ts", false},
		{"**/*.{test,spec}.?(c|m)[jt]s?(x)", "/other/a.test.ts", false},
		{"../shared/**/*.check.ts", "/shared/a.check.ts", true},
		{"./src/*.ts", "/r/src/a.ts", true},
		{"./src/*.ts", "/r/src/deep/a.ts", false},
		{"src/!(skip)/*.ts", "/r/src/anything.md", true},
		{"app/(group)/*.ts", "/r/app/x/a.ts", true},
	} {
		got := compileGlob("/r", tc.pattern).MatchString(tc.path)
		if got != tc.want {
			t.Errorf("%s against %s: %v, want %v (%s)", tc.pattern, tc.path, got, tc.want, compileGlob("/r", tc.pattern))
		}
	}
}
