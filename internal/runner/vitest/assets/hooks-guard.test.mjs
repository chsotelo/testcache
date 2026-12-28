import assert from 'node:assert/strict';
import childProcess from 'node:child_process';
import dgram from 'node:dgram';
import dns from 'node:dns';
import fs from 'node:fs';
import { createRequire } from 'node:module';
import net from 'node:net';
import os from 'node:os';
import path from 'node:path';
import { afterAll, beforeEach, test } from 'vitest';
import { promisify } from 'node:util';
import workerThreads from 'node:worker_threads';

const require = createRequire(import.meta.url);
const guard = require('./hooks-guard.cjs');

const refusals = [];
const targets = [];
guard.installChildProcessHooks({ refuse: (reason) => refusals.push(reason) });
guard.installWorkerThreadsHooks({ refuse: (reason) => refusals.push(reason) });
guard.installNetworkHooks({ network: (target) => targets.push(target) });

const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'tc-guard-'));
const script = path.join(dir, 'noop.js');
fs.writeFileSync(script, '');
afterAll(() => fs.rmSync(dir, { recursive: true, force: true }));
beforeEach(() => {
  refusals.length = 0;
  targets.length = 0;
});

const node = process.execPath;
const exited = (child) => new Promise((resolve) => child.on('exit', resolve));
const spawns = {
  spawn: () => exited(childProcess.spawn(node, [script])),
  spawnSync: () => childProcess.spawnSync(node, [script]),
  exec: () => promisify(childProcess.exec)(`"${node}" "${script}"`),
  execSync: () => childProcess.execSync(`"${node}" "${script}"`),
  execFile: () => promisify(childProcess.execFile)(node, [script]),
  execFileSync: () => childProcess.execFileSync(node, [script]),
  fork: () => exited(childProcess.fork(script)),
};

for (const [name, spawn] of Object.entries(spawns)) {
  test(`${name} is refused, naming the program and not its arguments`, async () => {
    await spawn();
    assert.equal(new Set(refusals).size, 1, JSON.stringify(refusals));
    assert.match(refusals[0], /^spawned a process: /);
    if (name !== 'fork') assert.equal(refusals[0], `spawned a process: ${node}`);
  });
}

test('a worker thread is refused', async () => {
  const worker = new workerThreads.Worker('0', { eval: true });
  await exited(worker);
  assert.deepEqual(refusals, ['spawned a process: [eval]']);
});

// Both are recorded as the call is made, so neither test needs a network: a sandbox that
// forbids sockets only changes the error that follows.
test('a TCP connection is recorded with its host and port', async () => {
  await new Promise((resolve) => net.connect(9, '127.0.0.1').on('error', () => {}).on('close', resolve));
  assert.ok(targets.includes('127.0.0.1:9'), JSON.stringify(targets));
});

test('every way to ask the DNS is recorded', async () => {
  const asks = {
    lookup: () => new Promise((resolve) => dns.lookup('localhost', resolve)),
    'promises.lookup': () => dns.promises.lookup('localhost'),
    lookupService: () => new Promise((resolve) => dns.lookupService('127.0.0.1', 80, resolve)),
    'Resolver.resolve4': () => {
      const resolver = new dns.Resolver({ timeout: 1, tries: 1 });
      resolver.setServers(['127.0.0.1:9']);
      return new Promise((resolve) => resolver.resolve4('localhost', resolve));
    },
  };
  for (const [name, ask] of Object.entries(asks)) {
    targets.length = 0;
    // Without a resolver the query fails; it was recorded before it was sent.
    await ask().catch(() => {});
    assert.ok(targets.some((t) => t.startsWith(name === 'lookupService' ? '127.0.0.1' : 'localhost')), `${name}: ${JSON.stringify(targets)}`);
  }
});

test('a datagram is recorded', () => {
  const socket = dgram.createSocket('udp4');
  socket.on('error', () => {});
  socket.send('x', 9, '127.0.0.1', () => socket.close());
  assert.ok(targets.includes('127.0.0.1:9'), JSON.stringify(targets));
});
