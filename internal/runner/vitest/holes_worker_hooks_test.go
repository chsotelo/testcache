package vitest

import (
	"strings"
	"testing"
)

const customEnvSource = `import { readFileSync } from 'node:fs';
export default {
  name: 'custom',
  viteEnvironment: 'ssr',
  transformMode: 'ssr',
  setup(global) {
    global.__tcEnvMode = readFileSync(new URL('../data/env-mode.txt', import.meta.url), 'utf8').trim();
    return { teardown() {} };
  },
};
`

const envModeTest = `import { expect, it } from 'vitest';
it('sees the environment mode', () => { expect((globalThis as any).__tcEnvMode).toBe('v1'); });
`

// A custom environment reads its input before the setup file runs. Every file of a worker that
// runs several of them has to depend on it, not only the first one.
func TestVitestWorkerEnvironmentSetupInvalidatesEveryFile(t *testing.T) {
	projDir := setupFullFixtureCopy(t)
	writeProjectFile(t, projDir, "env/custom-env.js", customEnvSource)
	writeProjectFile(t, projDir, "data/env-mode.txt", "v1\n")
	writeProjectFile(t, projDir, fileVitestConfig, `import { defineConfig } from 'vitest/config';
export default defineConfig({ test: { environment: './env/custom-env.js', pool: 'threads', fileParallelism: false } });
`)
	targets := []string{"tests/env-one.test.ts", "tests/env-two.test.ts"}
	for _, target := range targets {
		writeProjectFile(t, projDir, target, envModeTest)
	}
	for _, want := range []string{"0 cached, 2 run", "2 cached, 0 run"} {
		if code, out, _ := runVitestFixture(t, projDir, false, targets...); code != 0 || !strings.Contains(out, want) {
			t.Fatalf("exit %d, want %q:\n%s", code, want, out)
		}
	}

	writeProjectFile(t, projDir, "data/env-mode.txt", "v2\n")
	for _, target := range targets {
		assertRunOutcome(t, projDir, target, runExpectation{summarySubstr: summaryOneRun, wantFailure: true})
	}
}

// Setup files in parallel may run before tc's own has started coverage. The setup file that
// requires its helper is the one that does: it has no import to wait for.
func TestVitestWorkerParallelSetupHelperInvalidates(t *testing.T) {
	const esmHelper = "export function init() { (globalThis as any).__tcHelper = 1; }\n"
	cases := map[string]struct{ setup, helper, source string }{
		"imported": {"import { init } from './setup-helper';\ninit();\n", "setup-helper.ts", esmHelper},
		"required": {
			"import { createRequire } from 'node:module';\ncreateRequire(import.meta.url)('./setup-' + 'helper.cjs');\n",
			"setup-helper.cjs", "globalThis.__tcHelper = 1;\n",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			projDir := setupFullFixtureCopy(t)
			writeProjectFile(t, projDir, fileVitestConfig, `import { defineConfig } from 'vitest/config';
export default defineConfig({
  test: { environment: 'node', sequence: { setupFiles: 'parallel' }, setupFiles: ['./my-setup.ts'] },
});
`)
			writeProjectFile(t, projDir, "my-setup.ts", c.setup)
			writeProjectFile(t, projDir, c.helper, c.source)
			target := "tests/parallel-setup.test.ts"
			writeProjectFile(t, projDir, target, `import { expect, it } from 'vitest';
it('sees the helper', () => { expect((globalThis as any).__tcHelper).toBe(1); });
`)
			assertRunsThenHits(t, projDir, target)

			writeProjectFile(t, projDir, c.helper, strings.Replace(c.source, "= 1;", "= 2;", 1))
			assertRunOutcome(t, projDir, target, runExpectation{summarySubstr: summaryOneRun, wantFailure: true})
		})
	}
}

// Reading values through a listing is reading them, whatever call does it.
func TestVitestWorkerEnvDescriptorReadsInvalidate(t *testing.T) {
	for name, expr := range map[string]string{
		"getOwnPropertyDescriptors":            "Object.getOwnPropertyDescriptors(process.env).TC_FLAG?.value",
		"ownKeys then descriptors":             "Object.fromEntries(Reflect.ownKeys(process.env).map((k) => [k, Object.getOwnPropertyDescriptor(process.env, k)?.value])).TC_FLAG",
		"getOwnPropertyNames then descriptors": "Object.fromEntries(Object.getOwnPropertyNames(process.env).map((k) => [k, Object.getOwnPropertyDescriptor(process.env, k)?.value])).TC_FLAG",
	} {
		t.Run(name, func(t *testing.T) {
			projDir := setupFullFixtureCopy(t)
			target := "tests/env-desc.test.ts"
			writeProjectFile(t, projDir, target, `import { expect, it } from 'vitest';
it('reads the flag', () => { expect(`+expr+`).toBe('on'); });
`)
			t.Setenv("TC_FLAG", "on")
			assertRunsThenHits(t, projDir, target)
			t.Setenv("TC_FLAG", "off")
			assertRunOutcome(t, projDir, target, runExpectation{summarySubstr: summaryOneRun, wantFailure: true})
		})
	}
}

// A name that does not resolve never reaches the TCP handle, and the test still saw the answer.
func TestVitestWorkerFailedLookupIsNeverCached(t *testing.T) {
	for name, attempt := range map[string]string{
		"net.connect": `await new Promise((resolve) => net.connect({ host: 'svc.tc-test.invalid', port: 80 }).on('error', resolve));`,
		"fetch":       `await fetch('http://svc.tc-test.invalid/').catch(() => {});`,
	} {
		t.Run(name, func(t *testing.T) {
			projDir := setupFullFixtureCopy(t)
			target := "tests/lookup.test.ts"
			writeProjectFile(t, projDir, target, `import net from 'node:net';
import { it } from 'vitest';
it('tolerates an unknown host', async () => {
  `+attempt+`
});
`)
			assertNeverCached(t, projDir, target, "network access: svc.tc-test.invalid")
		})
	}
}

// Listing names stays narrow: a variable appearing elsewhere in the list is a miss, a value
// that was only listed is not.
func TestVitestWorkerEnvNameListingKeepsHits(t *testing.T) {
	projDir := setupFullFixtureCopy(t)
	target := "tests/env-names.test.ts"
	writeProjectFile(t, projDir, target, `import { expect, it } from 'vitest';
it('lists names', () => {
  expect(Object.getOwnPropertyNames(process.env)).toContain('TC_FLAG');
  expect(Reflect.ownKeys(process.env)).toContain('TC_FLAG');
});
`)
	t.Setenv("TC_FLAG", "on")
	assertRunsThenHits(t, projDir, target)
	t.Setenv("TC_FLAG", "off")
	assertRunOutcome(t, projDir, target, runExpectation{summarySubstr: summaryOneHit})
}
