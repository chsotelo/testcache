import assert from 'node:assert/strict';
import fs from 'node:fs';
import { createRequire } from 'node:module';
import os from 'node:os';
import path from 'node:path';
import { afterAll, test } from 'vitest';
import { promisify } from 'node:util';

const dir = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'tc-fs-')));
const file = path.join(dir, 'file');
const link = path.join(dir, 'link');
const sub = path.join(dir, 'sub');
fs.writeFileSync(file, 'x');
fs.symlinkSync(file, link);
fs.mkdirSync(sub);
fs.writeFileSync(path.join(sub, 'inner'), 'y');

const seen = [];
createRequire(import.meta.url)('./hooks-fs.cjs').installFsHooks((kind, p) => seen.push(`${kind} ${path.relative(dir, String(p)) || '.'}`));
afterAll(() => fs.rmSync(dir, { recursive: true, force: true }));

async function records(fn) {
  seen.length = 0;
  await fn();
  return [...new Set(seen)];
}

const callback = (name, ...args) => new Promise((resolve) => fs[name](...args, resolve));
const drain = (stream) => new Promise((resolve, reject) => stream.on('error', reject).on('end', resolve).resume());

const cases = {
  read: {
    path: 'file',
    calls: {
      readFileSync: () => fs.readFileSync(file),
      readFile: () => callback('readFile', file),
      'promises.readFile': () => fs.promises.readFile(file),
      createReadStream: () => drain(fs.createReadStream(file)),
      openAsBlob: () => fs.openAsBlob(file),
      'openSync then readSync': () => {
        const fd = fs.openSync(file, 'r');
        fs.readSync(fd, Buffer.alloc(1), 0, 1, 0);
        fs.closeSync(fd);
      },
      open: () => new Promise((resolve) => fs.open(file, 'r', (_err, fd) => fs.close(fd, resolve))),
      'promises.open': async () => (await fs.promises.open(file)).close(),
    },
  },
  exists: {
    path: 'file',
    calls: {
      existsSync: () => fs.existsSync(file),
      exists: () => new Promise((resolve) => fs.exists(file, resolve)),
      'promisified exists': () => promisify(fs.exists)(file),
    },
  },
  mode: {
    path: 'file',
    calls: {
      statSync: () => fs.statSync(file),
      stat: () => callback('stat', file),
      'promises.stat': () => fs.promises.stat(file),
      lstatSync: () => fs.lstatSync(file),
      lstat: () => callback('lstat', file),
      'promises.lstat': () => fs.promises.lstat(file),
      accessSync: () => fs.accessSync(file),
      access: () => callback('access', file),
      'promises.access': () => fs.promises.access(file),
    },
  },
  link: {
    path: 'link',
    calls: {
      readlinkSync: () => fs.readlinkSync(link),
      readlink: () => callback('readlink', link),
      'promises.readlink': () => fs.promises.readlink(link),
      realpathSync: () => fs.realpathSync(link),
      'realpathSync.native': () => fs.realpathSync.native(link),
      realpath: () => callback('realpath', link),
      'realpath.native': () => new Promise((resolve) => fs.realpath.native(link, resolve)),
      'promises.realpath': () => fs.promises.realpath(link),
    },
  },
  list: {
    path: 'sub',
    calls: {
      readdirSync: () => fs.readdirSync(sub),
      readdir: () => callback('readdir', sub),
      'promises.readdir': () => fs.promises.readdir(sub),
      opendirSync: () => fs.opendirSync(sub).closeSync(),
      opendir: () => new Promise((resolve) => fs.opendir(sub, (_err, d) => d.close(resolve))),
      'promises.opendir': async () => (await fs.promises.opendir(sub)).close(),
    },
  },
  tree: {
    path: 'sub',
    calls: {
      'readdirSync recursive': () => fs.readdirSync(sub, { recursive: true }),
      'promises.readdir recursive': () => fs.promises.readdir(sub, { recursive: true }),
    },
  },
};

for (const [kind, { path: target, calls }] of Object.entries(cases)) {
  for (const [name, call] of Object.entries(calls)) {
    test(`${name} records ${kind}`, async () => {
      const got = await records(call);
      assert.ok(got.includes(`${kind} ${target}`), `recorded ${JSON.stringify(got)}`);
    });
  }
}

test('writing and truncating opens record nothing', async () => {
  const got = await records(() => {
    fs.closeSync(fs.openSync(path.join(dir, 'new'), 'w'));
    fs.closeSync(fs.openSync(file, fs.constants.O_RDWR | fs.constants.O_TRUNC));
    fs.writeFileSync(file, 'x');
  });
  assert.deepEqual(got.filter((entry) => entry.startsWith('read')), []);
});

test('copies read their source, a copied tree all of it', async () => {
  const copies = {
    copyFileSync: () => fs.copyFileSync(file, path.join(dir, 'c1')),
    copyFile: () => callback('copyFile', file, path.join(dir, 'c2')),
    'promises.copyFile': () => fs.promises.copyFile(file, path.join(dir, 'c3')),
    cpSync: () => fs.cpSync(file, path.join(dir, 'c4')),
    cp: () => callback('cp', file, path.join(dir, 'c5')),
    'promises.cp': () => fs.promises.cp(file, path.join(dir, 'c6')),
  };
  for (const [name, copy] of Object.entries(copies)) {
    assert.ok((await records(copy)).includes('read file'), name);
  }
  const tree = await records(() => fs.cpSync(sub, path.join(dir, 'copied'), { recursive: true }));
  assert.ok(tree.includes('tree sub') && tree.includes('read sub/inner'), JSON.stringify(tree));
});

test('named ESM imports are hooked too', async () => {
  const { readFileSync } = await import('node:fs');
  const { readFile } = await import('node:fs/promises');
  assert.deepEqual(await records(() => readFileSync(file)), ['read file']);
  assert.ok((await records(() => readFile(file))).includes('read file'));
});

test('process.loadEnvFile reads the file', async () => {
  const env = path.join(dir, '.env');
  fs.writeFileSync(env, '');
  assert.ok((await records(() => process.loadEnvFile(env))).includes('read .env'));
});
