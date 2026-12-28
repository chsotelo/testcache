import assert from 'node:assert/strict';
import { createRequire } from 'node:module';
import { beforeEach, test } from 'vitest';

const { installEnvHook } = createRequire(import.meta.url)('./hooks-env.cjs');

const raw = { ALPHA: 'a', BETA: 'b', TESTCACHE_X: 'internal', TC_INVOKED_BY: 'x' };
const reads = new Set();
installEnvHook(raw, (key) => reads.add(key));
beforeEach(() => reads.clear());
const read = () => [...reads].sort();
const NAMES = 'tc:env-names';

test('get and has record the key, present or not', () => {
  assert.equal(process.env.ALPHA, 'a');
  assert.equal(process.env.MISSING, undefined);
  assert.ok('BETA' in process.env);
  assert.deepEqual(read(), ['ALPHA', 'BETA', 'MISSING']);
});

test("tc's own variables are no input", () => {
  assert.equal(process.env.TESTCACHE_X, 'internal');
  assert.equal(process.env.TC_INVOKED_BY, 'x');
  assert.deepEqual(read(), []);
});

test('listing the names records the listing, not the values', () => {
  Object.keys(process.env);
  assert.deepEqual(read(), [NAMES]);
});

test('for...in and Reflect.ownKeys reveal names only', () => {
  for (const key in process.env) assert.equal(typeof key, 'string');
  Reflect.ownKeys(process.env);
  Object.getOwnPropertyNames(process.env);
  assert.deepEqual(read(), [NAMES]);
});

test('a descriptor asked on its own reads the key', () => {
  Object.getOwnPropertyDescriptor(process.env, 'ALPHA');
  assert.deepEqual(read(), ['ALPHA']);
});

test('spread, entries and descriptors read every value', () => {
  for (const copy of [() => ({ ...process.env }), () => Object.entries(process.env), () => Object.getOwnPropertyDescriptors(process.env)]) {
    reads.clear();
    copy();
    assert.deepEqual(read(), ['ALPHA', 'BETA', NAMES]);
  }
});

test('structuredClone copies the environment and reads all of it', () => {
  const clone = structuredClone({ env: process.env });
  assert.equal(clone.env.ALPHA, 'a');
  assert.deepEqual(read(), ['ALPHA', 'BETA', NAMES]);
});

test('structuredClone still refuses a proxy that is not the environment', () => {
  for (const value of [new Proxy({}, {}), { env: process.env, state: new Proxy({}, {}) }]) {
    assert.throws(() => structuredClone(value), { name: 'DataCloneError' });
  }
});

test('structuredClone keeps or refuses the named properties of an array', () => {
  assert.throws(() => structuredClone(Object.assign([1], { bad: () => {} })), { name: 'DataCloneError' });
  const clone = structuredClone(Object.assign([1, , 3], { env: process.env }));
  assert.equal(clone.env.ALPHA, 'a');
  assert.deepEqual([clone.length, 1 in clone, clone[2]], [3, false, 3]);
});

test('set and delete change the environment without reading it', () => {
  process.env.GAMMA = 'g';
  assert.equal(raw.GAMMA, 'g');
  delete process.env.GAMMA;
  assert.equal('GAMMA' in raw, false);
  assert.deepEqual(read(), []);
});

test('os.homedir reads HOME', () => {
  createRequire(import.meta.url)('node:os').homedir();
  assert.deepEqual(read(), ['HOME', 'USERPROFILE']);
});
