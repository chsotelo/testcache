// Watches what makes a result depend on something no hash can cover: processes, threads and
// network connections. The caller decides what to do with each:
//   refuse(reason)                 a process or thread was started
//   network(target, host, hasPort) a connection was opened or a name was looked up
const { createRequire, syncBuiltinESMExports } = require('node:module');
const path = require('node:path');
const { mirrorFunction, hookFunction, toPathString, NODE_MODULES } = require('./hooks-common.cjs');

const req = createRequire(__filename);
const realpathSync = req('node:fs').realpathSync.bind(req('node:fs'));
const nodeModulesSegment = NODE_MODULES;
// Depth of hooked calls in progress: a hooked function calling another one is one event.
const depth = { cp: 0, net: 0 };

function formatProcessTarget(rawArg) {
  const p = toPathString(rawArg);
  if (p) {
    const firstLine = p.split(/\r?\n/, 1)[0].trim();
    return firstLine || 'unknown';
  }
  if (rawArg instanceof URL) {
    return rawArg.href;
  }
  return String(rawArg ?? 'unknown');
}

// programName is what tc keeps of a spawned command: the program. Its arguments can hold
// secrets, and the reason is stored and logged.
function programName(rawArg, isCommandLine) {
  const target = formatProcessTarget(rawArg);
  if (!isCommandLine) {
    return target;
  }
  const command = target.replace(/^(?:[A-Za-z_]\w*=(?:"[^"]*"|'[^']*'|\S*)\s+)+/, '');
  const word = /^(?:"([^"]*)"|'([^']*)'|(\S+))/.exec(command);
  return (word && (word[1] || word[2] || word[3])) || 'unknown';
}

function installChildProcessHooks({ refuse }) {
  const cjsCp = req('node:child_process');
  const methods = ['spawn', 'spawnSync', 'exec', 'execSync', 'execFile', 'execFileSync', 'fork'];
  for (const name of methods) {
    const orig = cjsCp[name];
    if (typeof orig !== 'function') {
      continue;
    }
    const recordSpawn = (args) => {
      if (depth.cp === 0) {
        // exec takes a command line, and so does any method given a shell.
        const isCommandLine = name === 'exec' || name === 'execSync' || args.some((arg) => arg && arg.shell);
        refuse(`spawned a process: ${programName(args[0], isCommandLine)}`);
      }
    };
    cjsCp[name] = mirrorFunction(
      function tcChildProcessHook(...args) {
        recordSpawn(args);
        depth.cp++;
        try {
          return orig.apply(this, args);
        } finally {
          depth.cp--;
        }
      },
      orig,
      recordSpawn,
    );
  }
  syncBuiltinESMExports();
}

const threadStreamWorkerSuffix = path.join('node_modules', 'thread-stream', 'lib', 'worker.js');

// installedModulePath returns the real path of a module when it lives in an installed package,
// and null when it does not or cannot be resolved. A workspace package linked into
// node_modules resolves to its source directory: that is project code, and tc cannot see what a
// worker thread imports from it.
function installedModulePath(spec, resolveFrom) {
  let file = toPathString(spec);
  if (!file) {
    return null;
  }
  if (!path.isAbsolute(file)) {
    if (file.startsWith('.') || !resolveFrom) {
      return null;
    }
    try {
      file = createRequire(resolveFrom).resolve(file);
    } catch {
      return null;
    }
  }
  let real;
  try {
    real = realpathSync(file);
  } catch {
    return null;
  }
  return real.includes(nodeModulesSegment) ? real : null;
}

// collectTransportTargets gathers every `target` a logger transport was asked to load, at any
// depth (single target, `targets`, `pipeline`). It returns null when the data is deeper or
// larger than a transport configuration ever is, so an unusual shape is refused, not guessed.
function collectTransportTargets(value, out = [], depth = 0, budget = { nodes: 0 }) {
  if (value === null || typeof value !== 'object') {
    return out;
  }
  if (depth > 8 || ++budget.nodes > 2000) {
    return null;
  }
  for (const [key, item] of Object.entries(value)) {
    if (key === 'target') {
      if (typeof item !== 'string') {
        return null;
      }
      out.push(item);
    } else if (collectTransportTargets(item, out, depth + 1, budget) === null) {
      return null;
    }
  }
  return out;
}

// isInstalledLoggerTransport recognizes the one worker thread tc lets a cached test start: the
// transport thread of thread-stream, the library pino uses to move log writing off the main
// thread. A worker's imports, file reads and env reads are invisible to tc's hooks, so any
// other worker makes the file uncacheable. This one is accepted only when everything it loads
// is an installed package: the worker script itself, the module it is told to import, and every
// transport target nested in its options. Installed packages are pinned by the lockfile and the
// install marker, which are part of every cache key. A transport written in the project, a
// relative target, or a target that cannot be resolved keeps the file uncacheable.
function isInstalledLoggerTransport(args) {
  const options = args[1];
  if (!options || typeof options !== 'object' || options.eval) {
    return false;
  }
  const entry = installedModulePath(args[0], null);
  if (!entry || !entry.endsWith(path.sep + threadStreamWorkerSuffix)) {
    return false;
  }
  const data = options.workerData;
  if (!data || typeof data !== 'object' || typeof data.filename !== 'string') {
    return false;
  }
  const loaded = installedModulePath(data.filename, null);
  if (!loaded) {
    return false;
  }
  const targets = collectTransportTargets(data.workerData);
  if (targets === null) {
    return false;
  }
  return targets.every((target) => installedModulePath(target, loaded) !== null);
}


function installWorkerThreadsHooks({ refuse }) {
  const cjsWt = req('node:worker_threads');
  const OrigWorker = cjsWt.Worker;
  if (typeof OrigWorker === 'function') {
    cjsWt.Worker = new Proxy(OrigWorker, {
      construct(target, args, newTarget) {
        if (!isInstalledLoggerTransport(args)) {
          const desc = args[1]?.eval ? '[eval]' : formatProcessTarget(args[0]);
          refuse(`spawned a process: ${desc}`);
        }
        return Reflect.construct(target, args, newTarget);
      },
    });
  }
  syncBuiltinESMExports();
}

function extractNetConnectTarget(rawArgs) {
  const args = rawArgs.length > 0 && Array.isArray(rawArgs[0]) ? rawArgs[0] : rawArgs;
  const first = args[0];
  if (first && typeof first === 'object' && !(first instanceof String)) {
    if (first.path) {
      return { target: String(first.path), host: '', hasPort: false };
    }
    const host = String(first.host || first.hostname || 'localhost');
    if (first.port !== undefined && first.port !== null && first.port !== '') {
      return { target: `${host}:${first.port}`, host, hasPort: true };
    }
    return { target: host, host, hasPort: false };
  }
  if (typeof first === 'number' || (typeof first === 'string' && /^\d+$/.test(first))) {
    const host = typeof args[1] === 'string' ? args[1] : 'localhost';
    return { target: `${host}:${first}`, host, hasPort: true };
  }
  if (typeof first === 'string') {
    return { target: first, host: '', hasPort: false };
  }
  return { target: 'unknown', host: '', hasPort: false };
}

function extractDgramSendTarget(args) {
  let port;
  let host;
  if (typeof args[1] === 'number' && typeof args[2] === 'number') {
    port = args[3];
    host = typeof args[4] === 'string' ? args[4] : 'localhost';
  } else if (typeof args[1] === 'number') {
    port = args[1];
    host = typeof args[2] === 'string' ? args[2] : 'localhost';
  }
  if (typeof port === 'number') {
    return { target: `${host}:${port}`, host, hasPort: true };
  }
  return { target: 'dgram', host: '', hasPort: false };
}

function extractDgramConnectTarget(args) {
  const port = args[0];
  const host = typeof args[1] === 'string' ? args[1] : 'localhost';
  if (port !== undefined && port !== null) {
    return { target: `${host}:${port}`, host, hasPort: true };
  }
  return { target: host, host, hasPort: false };
}


// Watches the calls that really open a connection: the connect methods of Node's TCP and pipe
// handles. net.Socket.prototype.connect is one level too high for that: a mocking library
// that intercepts at the socket (MSW 3 does) calls it for every mocked request, with its own
// lookup and a handle that never reaches the network, and every such test looked like
// network access. Returns false when the handles cannot be reached (process.binding gone),
// and the caller then keeps judging by Socket.prototype.connect: too strict, never too lax.
function installNativeConnectHooks(record) {
  const quiet = process.noDeprecation;
  try {
    // process.binding is deprecated (DEP0111) and warns under --pending-deprecation.
    process.noDeprecation = true;
    const tcpProto = process.binding('tcp_wrap')?.TCP?.prototype;
    const pipeProto = process.binding('pipe_wrap')?.Pipe?.prototype;
    if (typeof tcpProto?.connect !== 'function' || typeof tcpProto?.connect6 !== 'function') return false;
    if (typeof pipeProto?.connect !== 'function') return false;
    for (const method of ['connect', 'connect6']) {
      const orig = tcpProto[method];
      tcpProto[method] = function tcNativeTcpConnect(connectReq, address, port) {
        record(`${address}:${port}`, String(address), true);
        return orig.apply(this, arguments);
      };
    }
    const origPipeConnect = pipeProto.connect;
    pipeProto.connect = function tcNativePipeConnect(connectReq, address) {
      record(String(address), '', false);
      return origPipeConnect.apply(this, arguments);
    };
    return true;
  } catch {
    return false;
  } finally {
    process.noDeprecation = quiet;
  }
}


function installSocketHooks(record) {
  const cjsNet = req('node:net');
  const nativeConnects = installNativeConnectHooks(record);
  const origConnect = cjsNet.Socket?.prototype?.connect;
  if (typeof origConnect === 'function') {
    const recordConnect = (args) => {
      if (nativeConnects) return;
      const info = extractNetConnectTarget(args);
      record(info.target, info.host, info.hasPort);
    };
    cjsNet.Socket.prototype.connect = mirrorFunction(
      function tcNetConnectHook(...args) {
        recordConnect(args);
        depth.net++;
        try {
          return origConnect.apply(this, args);
        } finally {
          depth.net--;
        }
      },
      origConnect,
      recordConnect,
    );
  }
  const cjsDgram = req('node:dgram');
  for (const [name, extract] of [
    ['send', extractDgramSendTarget],
    ['connect', extractDgramConnectTarget],
  ]) {
    hookFunction(cjsDgram.Socket?.prototype, name, (args) => {
      const info = extract(args);
      record(info.target, info.host, info.hasPort);
    });
  }
}

const isDnsQuery = (name) => name === 'lookup' || name === 'lookupService' || name === 'reverse' || name.startsWith('resolve');

// Every way to ask the DNS: the functions of node:dns, their promise forms and both Resolver
// classes, which never go through lookup.
function installDnsHooks(record) {
  const cjsDns = req('node:dns');
  const cjsDnsPromises = req('node:dns/promises');
  const holders = new Set([
    cjsDns,
    cjsDnsPromises,
    cjsDns.promises,
    cjsDns.Resolver?.prototype,
    cjsDnsPromises.Resolver?.prototype,
  ]);
  for (const holder of holders) {
    if (!holder) continue;
    for (const name of Object.getOwnPropertyNames(holder).filter(isDnsQuery)) {
      hookFunction(holder, name, (args) => {
        if (depth.net === 0 && args[0]) {
          const host = String(args[0]);
          record(host, host, false);
        }
      });
    }
  }
}

function installNetworkHooks({ network }) {
  installSocketHooks(network);
  installDnsHooks(network);
  syncBuiltinESMExports();
}

module.exports = {
  installChildProcessHooks,
  installWorkerThreadsHooks,
  installNetworkHooks,
  formatProcessTarget,
  toPathString,
};
