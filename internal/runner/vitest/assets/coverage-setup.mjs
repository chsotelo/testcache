// Vitest processes a setup file as project code: it is transformed, sent to every worker and
// evaluated once per test file. This one only hands Vitest's hooks to worker-hooks.cjs, which
// Node loads directly. With everything here, that cost was a third of what tc adds to a run.
import { createRequire } from 'node:module';
import { afterAll, beforeEach, expect } from 'vitest';
await createRequire(import.meta.url)('./worker-hooks.cjs')({ afterAll, beforeEach, expect });
