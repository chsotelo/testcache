// Run with: node --test 'internal/runner/vitest/assets/*.test.mjs'
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { afterAll, test } from 'vitest';
import { FACTS_KEY, GLOB_KEY, createAnalysisPlugins } from './analysis.mjs';
import { buildGlobRecord, collectGlobCalls } from './analysis-glob.mjs';
import {
  buildModuleFacts,
  collectBareImports,
  collectDiscardedImports,
  collectMocks,
  collectStarImports,
  mockCandidatePath,
} from './analysis-imports.mjs';

// Hand-built ESTree nodes: the tests run without Vite, whose parsers build these.
const lit = (value) => ({ type: 'Literal', value });
const id = (name) => ({ type: 'Identifier', name });
const call = (callee, ...args) => ({ type: 'CallExpression', callee, arguments: args });
const member = (object, name) => ({ type: 'MemberExpression', computed: false, object, property: id(name) });
const statement = (expression) => ({ type: 'ExpressionStatement', expression });
const program = (...body) => ({ type: 'Program', body });
const importDecl = (source, specifiers = [], importKind = 'value') => ({
  type: 'ImportDeclaration',
  source: lit(source),
  specifiers,
  importKind,
});
const star = (source, extra = {}) => ({ type: 'ExportAllDeclaration', source: lit(source), exported: null, ...extra });
const importExpr = (source) => ({ type: 'ImportExpression', source: lit(source) });
const arrow = (...params) => ({ type: 'ArrowFunctionExpression', params, body: { type: 'BlockStatement', body: [] } });
const meta = { type: 'MetaProperty', meta: id('import'), property: id('meta') };
const glob = (...args) => call(member(meta, 'glob'), ...args);
const object = (entries) => ({
  type: 'ObjectExpression',
  properties: Object.entries(entries).map(([key, value]) => ({ type: 'Property', kind: 'init', key: id(key), value })),
});

const root = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'tc-analysis-')));
afterAll(() => fs.rmSync(root, { recursive: true, force: true }));
for (const file of ['src/main.js', 'src/dep.js', 'src/barrel.js']) {
  fs.mkdirSync(path.dirname(path.join(root, file)), { recursive: true });
  fs.writeFileSync(path.join(root, file), '');
}
const resolveId = async (spec) => (spec.startsWith('.') ? path.join(root, 'src', spec) : spec);

test('glob calls keep literal patterns and static options only', () => {
  const calls = collectGlobCalls(
    program(
      statement(glob(lit('./a/*.js'))),
      statement(glob({ type: 'ArrayExpression', elements: [lit('./b/*.js'), lit('!./b/x.js')] }, object({ eager: lit(true) }))),
      statement(glob(id('pattern'))),
      statement(call(member(id('other'), 'glob'), lit('./c/*'))),
    ),
  );
  assert.deepEqual(calls, [
    { globs: ['./a/*.js'], options: {} },
    { globs: ['./b/*.js', '!./b/x.js'], options: { eager: true } },
    // A pattern that is no literal: what it matches is unknown.
    null,
  ]);
});

test('a glob record resolves its patterns against the importer and the root', async () => {
  const importer = path.join(root, 'src/main.js');
  const record = await buildGlobRecord(
    { globs: ['./pages/*.js', '/shared/**/*.ts', '!./pages/skip.js'], options: { query: '?raw' } },
    root,
    importer,
    async (spec) => spec,
  );
  assert.deepEqual(
    record.affirmed.map((entry) => [entry.resolved, entry.staticBase]),
    [
      [path.join(root, 'src/pages/*.js'), path.join(root, 'src/pages')],
      [path.join(root, 'shared/**/*.ts'), path.join(root, 'shared')],
    ],
  );
  assert.deepEqual(record.negated, [path.join(root, 'src/pages/skip.js')]);
  assert.equal(record.query, '?raw');
});

test('a glob with only negations or unresolved aliases is dropped', async () => {
  const importer = path.join(root, 'src/main.js');
  assert.equal(await buildGlobRecord({ globs: ['!./a'], options: {} }, root, importer, async (s) => s), null);
  assert.equal(await buildGlobRecord({ globs: ['@x/*'], options: {} }, root, importer, async (s) => s), null);
});

test('bare and discarded imports are those nothing is read from', () => {
  const ast = program(
    importDecl('./bare'),
    importDecl('./named', [{}]),
    importDecl('./types', [], 'type'),
    statement({ type: 'AwaitExpression', argument: importExpr('./awaited') }),
    statement(call(member(importExpr('./chained'), 'then'), arrow())),
    statement(call(member(importExpr('./used'), 'then'), arrow(id('m')))),
    statement(call(member(id('Promise'), 'all'), { type: 'ArrayExpression', elements: [call(id('require'), lit('./req'))] })),
  );
  assert.deepEqual(collectBareImports(ast), ['./bare']);
  assert.deepEqual(collectDiscardedImports(ast), ['./awaited', './chained', './req']);
});

test('star barrels list their targets, without namespace or type re-exports', () => {
  const ast = program(star('./dep'), star('./named', { exported: id('ns') }), star('./types', { exportKind: 'type' }));
  assert.deepEqual(collectStarImports(ast), ['./dep']);
});

test('mocks tell whether they have a factory', () => {
  const mock = (object_, method, ...args) => statement(call(member(id(object_), method), ...args));
  const ast = program(
    mock('vi', 'mock', lit('./a')),
    mock('vitest', 'doMock', importExpr('./b')),
    mock('vi', 'mock', lit('./factory'), arrow()),
    mock('vi', 'spyOn', lit('./spy')),
    mock('other', 'mock', lit('./other')),
  );
  assert.deepEqual(
    collectMocks(ast).map((m) => `${m.spec} ${m.hasFactory}`),
    ['./a false', './b false', './factory true'],
  );
});

test('the mock candidate of a local file is beside it, of a package under the root', () => {
  const dep = path.join(root, 'src/dep.js');
  assert.equal(mockCandidatePath('./dep', dep, root), path.join(root, 'src/__mocks__/dep.js'));
  assert.equal(mockCandidatePath('@scope/pkg', '/x/node_modules/pkg.js', root), path.join(root, '__mocks__/@scope'));
});

test('module facts join barrels, side effects and mocks', async () => {
  const facts = await buildModuleFacts(
    program(star('./dep.js'), star('some-package'), importDecl('./barrel.js'), statement(call(member(id('vi'), 'mock'), lit('./dep.js')))),
    root,
    resolveId,
  );
  assert.deepEqual(facts, {
    starTargets: [path.join(root, 'src/dep.js')],
    externalStar: true,
    bareImports: [path.join(root, 'src/barrel.js')],
    mockCandidates: [path.join(root, 'src/__mocks__/dep.js')],
    mockTargets: [path.join(root, 'src/dep.js')],
  });
  assert.equal(await buildModuleFacts(program(), root, resolveId), null);
});

test('the plugins publish facts and globs, and mark a glob they cannot parse', async () => {
  const importer = path.join(root, 'src/main.js');
  let ast = program(importDecl('./dep.js'), statement(glob(lit('./pages/*.js'))));
  const { early } = createAnalysisPlugins(root, { parseSync: () => ({ program: ast, errors: [] }) });
  const context = { resolve: async (spec) => ({ id: await resolveId(spec) }) };
  const transform = () => early.transform.handler.call(context, "import './dep.js'; import.meta.glob('./pages/*.js')", importer);
  await transform();
  assert.deepEqual(globalThis[FACTS_KEY].get(importer).bareImports, [path.join(root, 'src/dep.js')]);
  assert.equal(globalThis[GLOB_KEY].get(importer).length, 1);
  ast = null;
  createAnalysisPlugins(root, {});
  await transform();
  assert.match(globalThis[FACTS_KEY].get(importer).uncacheable, /could not parse main\.js/);
});
