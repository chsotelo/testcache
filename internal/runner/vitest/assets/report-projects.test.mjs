import assert from 'node:assert/strict';
import { test } from 'vitest';
import { projectLabel } from './main-util.mjs';
import { collectProjectReports, dedupeProjectRecords, hashedConfig, projectRefusal } from './report-projects.mjs';

const config = (name, extra = {}) => ({ name, pool: 'forks', include: ['**/*.test.js'], root: '/p', ...extra });
const project = (name, extra) => ({ config: config(name, extra), vite: { config: { envDir: '/p' } } });

test('a project is labelled by its name or its label', () => {
  assert.equal(projectLabel({ name: 'a' }), 'a');
  assert.equal(projectLabel({ name: { label: 'b', color: 'red' } }), 'b');
  assert.equal(projectLabel({ name: 3 }), '');
  assert.equal(projectLabel(undefined), '');
});

test('one record is kept per name, every unnamed one', () => {
  const records = [{ name: 'a', n: 1 }, { name: 'a', n: 2 }, { name: '' }, { name: '' }];
  assert.deepEqual(dedupeProjectRecords(records), [records[0], records[2], records[3]]);
});

test('the report drops the single root project and refuses the ones it cannot tell apart', () => {
  const reports = (...projects) => collectProjectReports({ projects });
  assert.deepEqual(reports(project(''), project('a'), project('b')).map((r) => [r.name, r.reason]), [
    ['a', undefined],
    ['b', undefined],
  ]);
  const unnamed = reports(project(''), project(''));
  assert.equal(unnamed.length, 2);
  for (const report of unnamed) assert.ok(report.reason);
  const [broken] = reports({ config: undefined }, project('a'), project('b'));
  assert.equal(broken.name, 'a');
});

test('what makes a project uncacheable', () => {
  assert.equal(projectRefusal(config('a')), '');
  const cases = {
    'browser mode': { browser: { enabled: true } },
    fsModuleCache: { experimental: { fsModuleCache: true } },
    'vm pool': { pool: 'vmThreads' },
    'custom pool': { pool: 'edge' },
    'isolate: false': { poolOptions: { forks: { isolate: false } } },
    'sequence.shuffle': { sequence: { shuffle: { files: true } } },
  };
  for (const [reason, extra] of Object.entries(cases)) {
    assert.ok(projectRefusal(config('a', extra)).includes(reason), reason);
  }
});

test('the hashed config does not depend on order, machine or tc', () => {
  process.env.TESTCACHE_SETUP_FILE = '/cache/setup.mjs';
  process.env.INHERITED = 'same';
  const one = hashedConfig('a', config('a', {
    setupFiles: ['/cache/setup.mjs', '/p/b.js', '/p/a.js'],
    include: ['y', 'x'],
    exclude: ['n', 'm'],
    env: { B: '2', A: '1', INHERITED: 'same' },
    sequence: { seed: 1, shuffle: false },
    maxWorkers: 2,
  }));
  const two = hashedConfig('a', config('a', {
    setupFiles: ['/q/a.js', '/q/b.js'],
    include: ['x', 'y'],
    exclude: ['m', 'n'],
    env: { A: '1', B: '2' },
    sequence: { seed: 99, shuffle: false },
    maxWorkers: 8,
    root: '/q',
  }));
  delete process.env.TESTCACHE_SETUP_FILE;
  delete process.env.INHERITED;
  assert.equal(JSON.stringify(one), JSON.stringify(two));
  assert.deepEqual(one.setupFiles, ['a.js', 'b.js']);
});

test('what a config sets changes the hash', () => {
  const base = JSON.stringify(hashedConfig('a', config('a')));
  for (const extra of [{ environment: 'jsdom' }, { define: { X: 1 } }, { env: { A: '1' } }, { deps: { inline: ['x'] } }]) {
    assert.notEqual(JSON.stringify(hashedConfig('a', config('a', extra))), base, JSON.stringify(extra));
  }
});
