// What the adapters say when Vitest does not have the shape they know.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import { createRequire } from 'node:module';
import os from 'node:os';
import path from 'node:path';
import { afterAll, test } from 'vitest';
import {
  addTransformPlugins,
  checkProject,
  checkRun,
  hasParser,
  mainGraphFiles,
  markRunMissing,
  restrictToFiles,
  runnerFiles,
  staticImportGraph,
} from './vitest-main.mjs';

const worker = createRequire(import.meta.url)('./vitest-worker.cjs');

// Vitest reads its own state from the same global, so it is back before the test ends.
function withWorkerState(state, check) {
  const real = globalThis.__vitest_worker__;
  globalThis.__vitest_worker__ = state;
  try {
    check();
  } finally {
    globalThis.__vitest_worker__ = real;
  }
}

const capability = (name) => `tc cannot read Vitest internals it needs (capability: ${name})`;
const project = (config = {}, extra = {}) => ({
  config: { pool: 'forks', include: [], ...config },
  vite: { config: {}, environments: {} },
  ...extra,
});

test('a project of the known shape lacks nothing', () => {
  assert.equal(checkProject(project()), '');
  const graph = { __vitest__: { moduleGraph: { idToModuleMap: new Map() } } };
  assert.equal(checkProject(project({ globalSetup: ['a'] }, { vite: { config: {}, environments: graph } })), '');
  assert.equal(checkProject(project({ globalSetup: 'a' }, { runner: { moduleCache: new Map() } })), '');
});

test('each missing shape of a project is named', () => {
  assert.equal(checkProject(project({ pool: undefined })), capability('resolved-config'));
  assert.equal(checkProject(project({}, { vite: undefined })), capability('project-vite-config'));
  assert.equal(checkProject(project({ globalSetup: ['a'] })), capability('main-module-list'));
  const unrestricted = project();
  restrictToFiles(unrestricted, (files) => files);
  assert.equal(checkProject(unrestricted), capability('glob-test-files'));
});

test('restrictToFiles narrows what a known project globs', async () => {
  class Project {
    async globTestFiles() {
      return { testFiles: ['a', 'b'], typecheckTestFiles: ['c'] };
    }
  }
  const restricted = new Project();
  restrictToFiles(restricted, (files) => files.filter((f) => f !== 'b'));
  assert.deepEqual(await restricted.globTestFiles(), { testFiles: ['a'], typecheckTestFiles: ['c'] });
});

test('missing module lists, graphs and containers are not mistaken for empty ones', () => {
  assert.deepEqual(mainGraphFiles({}), []);
  assert.deepEqual(runnerFiles({}), []);
  assert.equal(staticImportGraph({ viteEnvironment: {} }), null);
  assert.equal(staticImportGraph({}), null);
  const graph = { getModuleById: () => undefined };
  assert.equal(staticImportGraph({ project: { vite: { moduleGraph: graph } } }), graph);
  assert.equal(staticImportGraph({ viteEnvironment: { moduleGraph: graph } }), graph);
  assert.equal(addTransformPlugins({ plugins: [] }, {}), false);
  assert.equal(addTransformPlugins({ plugins: [], pluginContainer: { getSortedPlugins: () => [] } }, {}), false);
  assert.equal(hasParser({}), false);
});

test('a run without the known shape of Vitest is refused', () => {
  const vitest = { config: {}, projects: [], vite: { config: {} } };
  assert.equal(checkRun(vitest), '');
  assert.equal(checkRun({ ...vitest, projects: undefined }), capability('vitest-state'));
  assert.equal(checkRun(undefined), capability('vitest-state'));
  markRunMissing('vite-parser');
  assert.equal(checkRun(vitest), capability('vite-parser'));
});

test('a worker without its state, snapshot methods or runner says so', async () => {
  withWorkerState(undefined, () => assert.equal(worker.checkWorkerState(), capability('worker-state')));
  assert.equal(worker.hookSnapshotEnvironment(undefined, () => {}), '');
  assert.equal(worker.hookSnapshotEnvironment({}, () => {}), capability('snapshot-environment'));
  const whole = { readSnapshotFile: async () => '', resolveRawPath: async (_t, raw) => raw };
  const read = [];
  assert.equal(worker.hookSnapshotEnvironment(whole, (file) => read.push(file)), '');
  await whole.readSnapshotFile('s');
  await whole.resolveRawPath('t', 'r');
  assert.deepEqual(read, ['s', 'r']);
});

const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'tc-capability-'));
afterAll(() => fs.rmSync(dir, { recursive: true, force: true }));
fs.writeFileSync(path.join(dir, 'package.json'), '{"type":"module"}');
fs.writeFileSync(path.join(dir, 'runners.js'), 'export class Other {}');

test('a runner without the end of a file is named', async () => {
  assert.equal(await worker.patchFileEnd(path.join(dir, 'config.js'), () => {}), capability('runner-file-end'));
});

test('versions and the order of cleanups', () => {
  assert.deepEqual(worker.parseVersion('3.2.7'), { major: 3, minor: 2 });
  assert.equal(worker.loadsThroughViteNode({ major: 3 }), true);
  assert.equal(worker.loadsThroughViteNode({ major: 4 }), false);
  assert.equal(worker.cleansUpInOrder({ major: 3, minor: 1 }), false);
  assert.equal(worker.cleansUpInOrder({ major: 3, minor: 2 }), true);
  withWorkerState({ ctx: {}, config: { sequence: { hooks: 'list' } } }, () => {
    assert.equal(worker.cleansUpInOrder({ major: 4, minor: 0 }), false);
    assert.equal(worker.checkWorkerState(), '');
  });
});

test('every file of the project that runs before the setup file is named', () => {
  assert.equal(worker.codeBeforeSetup({ environment: 'node' }), '');
  for (const config of [
    { environment: './env.js' },
    { environmentMatchGlobs: [['**', './env.js']] },
    { sequence: { setupFiles: 'parallel' } },
    { runner: '/p/runner.js' },
    { snapshotEnvironment: './snap.js' },
    { snapshotOptions: { snapshotEnvironment: '/p/snap.js' } },
  ]) {
    assert.notEqual(worker.codeBeforeSetup(config), '', JSON.stringify(config));
  }
});
