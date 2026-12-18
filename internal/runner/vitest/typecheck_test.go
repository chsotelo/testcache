package vitest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const typecheckTsconfig = `{
  // comments and trailing commas, as tsconfig files have them
  "compilerOptions": {
    "target": "es2022",
    "module": "esnext",
    "moduleResolution": "bundler",
    "strict": true,
    "skipLibCheck": true,
    "noEmit": true,
    "types": [],
  },
  "include": ["src", "tests"],
}
`

// setupTypecheckProject is the fixture with type checking on and one type test, which reads
// src/shape.ts and nothing else of the project.
func setupTypecheckProject(t *testing.T, ignoreSourceErrors bool) string {
	t.Helper()
	projDir, _ := setupFixtureCopy(t)
	// As under npm test: the project's own tsc comes first. Vitest 3 runs whatever tsc the
	// PATH has, which on a developer machine can be a global one.
	t.Setenv("PATH", filepath.Join(projDir, "node_modules", ".bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	typecheck := "{ enabled: true }"
	if ignoreSourceErrors {
		typecheck = "{ enabled: true, ignoreSourceErrors: true }"
	}
	writeFixtureFile(t, filepath.Join(projDir, "vitest.config.ts"),
		"import { defineConfig } from 'vitest/config';\nexport default defineConfig({ test: { typecheck: "+typecheck+" } });\n")
	writeFixtureFile(t, filepath.Join(projDir, "tsconfig.json"), typecheckTsconfig)
	writeFixtureFile(t, filepath.Join(projDir, "src", "shape.ts"), "export interface Shape {\n  width: number;\n}\n")
	writeFixtureFile(t, filepath.Join(projDir, "src", "unrelated.ts"), "export const unrelated = 1;\n")
	writeFixtureFile(t, filepath.Join(projDir, "tests", "shape.test-d.ts"), `import { expectTypeOf, test } from 'vitest';
import type { Shape } from '../src/shape';

test('width is a number', () => {
  expectTypeOf<Shape['width']>().toEqualTypeOf<number>();
});
`)
	code, out, errOut := runVitestFixture(t, projDir, false)
	if code != 0 || !strings.Contains(out, " 0 cached") {
		t.Fatalf("cold run: code=%d\n%s%s", code, out, errOut)
	}
	return projDir
}

func assertTypecheckRun(t *testing.T, projDir string, wantCode int, wantOut string) string {
	t.Helper()
	code, out, errOut := runVitestFixture(t, projDir, false)
	if code != wantCode || !strings.Contains(out+errOut, wantOut) {
		t.Fatalf("want code=%d and %q, got code=%d\n%s%s", wantCode, wantOut, code, out, errOut)
	}
	return out + errOut
}

// By default Vitest fails the run on a type error anywhere in the program, so a type test is
// replayed only while no file of the program changes.
func TestTypeTestIsCachedWhileTheProgramIsUnchanged(t *testing.T) {
	projDir := setupTypecheckProject(t, false)
	assertTypecheckRun(t, projDir, 0, " 0 run")
	entries := mustExplain(t, projDir, "tests/shape.test-d.ts")
	if len(entries) != 1 || !entries[0].Cached {
		t.Fatalf("the type test must be cached: %+v", entries)
	}

	writeFixtureFile(t, filepath.Join(projDir, "src", "unrelated.ts"), "export const unrelated = 2;\n")
	assertTypecheckRun(t, projDir, 0, " 1 run")
	assertTypecheckRun(t, projDir, 0, " 0 run")

	// A type error outside the type tests fails the run: the type test must run again to show it.
	writeFixtureFile(t, filepath.Join(projDir, "src", "unrelated.ts"), "export const unrelated: number = 'one';\n")
	assertTypecheckRun(t, projDir, 1, "Unhandled Source Error")
	assertTypecheckRun(t, projDir, 1, "Unhandled Source Error")
}

// With typecheck.ignoreSourceErrors only the type test's own result counts: it depends on the
// files tsc reached from it.
func TestTypeTestWithIgnoredSourceErrorsDependsOnWhatItReaches(t *testing.T) {
	projDir := setupTypecheckProject(t, true)
	assertTypecheckRun(t, projDir, 0, " 0 run")

	writeFixtureFile(t, filepath.Join(projDir, "src", "unrelated.ts"), "export const unrelated = 2;\n")
	assertTypecheckRun(t, projDir, 0, " 0 run")

	writeFixtureFile(t, filepath.Join(projDir, "src", "shape.ts"), "export interface Shape {\n  width: string;\n}\n")
	assertTypecheckRun(t, projDir, 1, "1 failed")
}

// tsc reads comments: removing a // @ts-expect-error makes the program fail. Normalized
// hashing ignores comments, so type tests are keyed on the bytes of each file.
func TestTypeTestSeesCommentDirectives(t *testing.T) {
	projDir := setupTypecheckProject(t, false)
	shape := "export interface Shape {\n  width: number;\n}\n"
	writeFixtureFile(t, filepath.Join(projDir, "src", "shape.ts"),
		shape+"// @ts-expect-error a string is not a number\nexport const broken: number = 'x';\n")
	assertTypecheckRun(t, projDir, 0, " 1 run")
	assertTypecheckRun(t, projDir, 0, " 0 run")

	writeFixtureFile(t, filepath.Join(projDir, "src", "shape.ts"),
		shape+"// a string is not a number\nexport const broken: number = 'x';\n")
	assertTypecheckRun(t, projDir, 1, "Unhandled Source Error")
}

// A new file in the program is in no recorded dependency: the listing of the project's files
// is part of the key, so the type test runs again and tsc sees it.
func TestTypeTestSeesNewFiles(t *testing.T) {
	projDir := setupTypecheckProject(t, false)
	assertTypecheckRun(t, projDir, 0, " 0 run")

	writeFixtureFile(t, filepath.Join(projDir, "src", "added.ts"), "export const added: number = 'one';\n")
	assertTypecheckRun(t, projDir, 1, "Unhandled Source Error")
}

// Vitest fails a run on an error no test owns, such as a promise rejected and never handled,
// while every file passes. Nothing of that run is stored: a replayed pass would hide it.
func TestRunWithUnhandledErrorStoresNothing(t *testing.T) {
	projDir, _ := setupFixtureCopy(t)
	writeFixtureFile(t, filepath.Join(projDir, "tests", "leak.test.ts"), `import { expect, test } from 'vitest';
test('leaks a rejection', () => {
  Promise.reject(new Error('boom from leak'));
  expect(1).toBe(1);
});
`)
	for range 2 {
		code, out, errOut := runVitestFixture(t, projDir, false)
		if code == 0 || !strings.Contains(out, " 0 cached") {
			t.Fatalf("the unhandled rejection must fail every run: code=%d\n%s%s", code, out, errOut)
		}
	}
	entries := mustExplain(t, projDir, "tests/leak.test.ts")
	if len(entries) != 1 || entries[0].Cached || !strings.Contains(entries[0].Reason, "unhandled error") {
		t.Fatalf("explain must name the unhandled error: %+v", entries)
	}
}
