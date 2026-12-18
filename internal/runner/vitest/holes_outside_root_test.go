package vitest

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const outsideRootTarget = "tests/outside-root.test.ts"

// setupOutsideModule makes the fixture its own repository and gives one test a module that
// lives next to it. It is what tc sees in a monorepo package whose root has no .git.
func setupOutsideModule(t *testing.T) (projDir, sharedPath string) {
	t.Helper()
	projDir = setupFullFixtureCopy(t)
	gitOut(t, projDir, "init", "-q")
	sharedPath = filepath.Join(filepath.Dir(projDir), "shared.ts")
	writeFixtureFile(t, sharedPath, "export function label(): string {\n  return 'ok';\n}\n")
	writeFixtureFile(t, filepath.Join(projDir, filepath.FromSlash(outsideRootTarget)), `import { expect, it } from 'vitest';
import { label } from '../../shared';
it('uses a module outside the repository', () => {
  expect(label()).toBe('ok');
});
`)
	return projDir, sharedPath
}

// A test that runs code from outside the root tc tracks cannot be keyed on it. Its pass was
// cached anyway, without that file, and replayed after the file changed.
func TestVitestModuleOutsideTheRootIsNotCached(t *testing.T) {
	projDir, sharedPath := setupOutsideModule(t)
	assertRunOutcome(t, projDir, outsideRootTarget, runExpectation{summarySubstr: summaryOneRun})
	assertRunOutcome(t, projDir, outsideRootTarget, runExpectation{summarySubstr: summaryOneRun})

	writeFixtureFile(t, sharedPath, "export function label(): string {\n  return 'changed';\n}\n")
	assertRunOutcome(t, projDir, outsideRootTarget, runExpectation{summarySubstr: summaryOneRun, wantFailure: true})
}

func TestRealPathsOutsideModules(t *testing.T) {
	base := resolveRealPath(t.TempDir())
	repo := filepath.Join(base, "packages", "app")
	runtimeDir := filepath.Join(base, "cache", "runtime")
	writeTree(t, base, map[string]string{
		"packages/app/src/a.ts":            "\n",
		"packages/i18n/src/index.ts":       "\n",
		"packages/app/node_modules/p/x.js": "\n",
		"store/node_modules/q/index.js":    "\n",
		"cache/runtime/coverage-setup.mjs": "\n",
	})
	at := func(rel string) string { return filepath.Join(base, filepath.FromSlash(rel)) }
	got := newRealPaths(repo, runtimeDir).outsideModules([]string{
		at("packages/app/src/a.ts"),            // inside the repository: tracked as usual
		at("packages/i18n/src/index.ts"),       // a sibling package
		at("packages/i18n/src/index.ts"),       // reported twice
		at("packages/app/node_modules/p/x.js"), // an installed package
		at("store/node_modules/q/index.js"),    // an installed package in a shared store
		at("cache/runtime/coverage-setup.mjs"), // tc's own runtime files
		"/@vite/env",                           // a Vite virtual path: no such file
	})
	if want := []string{at("packages/i18n/src/index.ts")}; !reflect.DeepEqual(got, want) {
		t.Fatalf("outsideModules = %v, want %v", got, want)
	}
}

func TestOutsideRootReason(t *testing.T) {
	root := filepath.FromSlash("/mono/packages/app")
	one := []string{filepath.FromSlash("/mono/packages/i18n/src/index.ts")}
	if got := outsideRootReason(root, one); !strings.Contains(got, "../i18n/src/index.ts") || !strings.Contains(got, root) {
		t.Fatalf("the reason must name the module and the root: %q", got)
	}
	two := append(one, filepath.FromSlash("/mono/packages/ui/b.ts"))
	if got := outsideRootReason(root, two); !strings.Contains(got, "and 1 more") {
		t.Fatalf("the reason must say how many more: %q", got)
	}
}
