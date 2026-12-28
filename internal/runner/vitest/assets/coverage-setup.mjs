// Vitest processes a setup file as project code: it is transformed, sent to every worker and
// evaluated once per test file. This one only hands Vitest's hooks to worker-hooks.cjs, which
// Node loads directly. With everything here, that cost was a third of what tc adds to a run.
import { createRequire } from 'node:module';
import * as vitest from 'vitest';
const { afterAll, beforeAll, beforeEach, expect } = vitest;
const aroundAll = 'aroundAll' in vitest ? vitest.aroundAll : undefined;
let install;
try {
  install = createRequire(import.meta.url)('./worker-bundle.cjs');
} catch {
  // The cache was deleted during the run. The test still runs, and without a record of the
  // hooks its pass is not stored.
}
await install?.({ afterAll, aroundAll, beforeAll, beforeEach, expect });
