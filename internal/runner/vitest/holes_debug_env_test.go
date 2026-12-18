package vitest

import (
	"path/filepath"
	"testing"
)

const debugLikeSource = `exports.inspectOpts = Object.keys(process.env).filter(key => {
	return /^debug_/i.test(key);
}).reduce((obj, key) => {
	obj[key.substring(6).toLowerCase()] = process.env[key];
	return obj;
}, {});
`

func debugEnvTest(spec string) string {
	return `import { createRequire } from 'node:module';
import { expect, it } from 'vitest';
const req = createRequire(import.meta.url);
it('loads a package that looks for its options in the environment', () => {
  expect(typeof req('` + spec + `').inspectOpts).toBe('object');
});
`
}

// The debug package lists the environment when it loads, to find DEBUG_* variables. A test
// that loads it depends on those names only: a variable that has nothing to do with it (a git
// hook, another terminal or an agent always brings some) keeps the cache; a DEBUG_* one does not.
func TestVitestDebugPackageListingDependsOnDebugNamesOnly(t *testing.T) {
	projDir := setupFullFixtureCopy(t)
	modules := ownNodeModules(t, projDir)
	writePackages(t, modules, map[string]string{"debug/src/node.js": debugLikeSource})
	target := "tests/debug-env.test.ts"
	writeFixtureFile(t, filepath.Join(projDir, filepath.FromSlash(target)), debugEnvTest("debug/src/node.js"))

	assertRunOutcome(t, projDir, target, runExpectation{summarySubstr: summaryOneRun})
	t.Setenv("TC_TEST_UNRELATED_VARIABLE", "1")
	assertRunOutcome(t, projDir, target, runExpectation{summarySubstr: "tc: 1 file, 1 cached, 0 run"})
	t.Setenv("DEBUG_COLORS", "no")
	assertRunOutcome(t, projDir, target, runExpectation{summarySubstr: summaryOneRun})
	assertRunOutcome(t, projDir, target, runExpectation{summarySubstr: "tc: 1 file, 1 cached, 0 run"})
}

// Any other listing still depends on every name: the same code outside the debug package, a
// debug file that lists the environment a second way, and project code.
func TestVitestOtherEnvListingsDependOnEveryName(t *testing.T) {
	projDir := setupFullFixtureCopy(t)
	modules := ownNodeModules(t, projDir)
	writePackages(t, modules, map[string]string{
		"not-debug/src/node.js":   debugLikeSource,
		"debug/src/node.js":       debugLikeSource + "exports.all = Object.assign({}, process.env);\nexports.copy = { ...process.env };\n",
		"debug-fork/src/node.js":  debugLikeSource,
		"debug-fork/package.json": `{"name":"debug-fork","version":"1.0.0"}`,
	})
	cases := map[string]string{
		"same code in another package":         "not-debug/src/node.js",
		"debug file with a second listing":     "debug/src/node.js",
		"package whose name only starts alike": "debug-fork/src/node.js",
	}
	i := 0
	for name, spec := range cases {
		i++
		target := "tests/env-listing-" + string(rune('0'+i)) + ".test.ts"
		t.Run(name, func(t *testing.T) {
			writeFixtureFile(t, filepath.Join(projDir, filepath.FromSlash(target)), debugEnvTest(spec))
			assertRunOutcome(t, projDir, target, runExpectation{summarySubstr: summaryOneRun})
			t.Setenv("TC_TEST_UNRELATED_"+string(rune('A'+i)), "1")
			assertRunOutcome(t, projDir, target, runExpectation{summarySubstr: summaryOneRun})
		})
	}
}
