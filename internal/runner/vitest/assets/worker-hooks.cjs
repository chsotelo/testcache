module.exports = async function install({ afterAll, beforeEach, expect }) {
const crypto = require('node:crypto');
const { createRequire, syncBuiltinESMExports } = require('node:module');
const path = require('node:path');
const { fileURLToPath } = require('node:url');
const { promisify } = require('node:util');


const HOOK_KEY = Symbol.for('testcache.workerHooks');
// Set by tc's own integrations on the way to this run; never an input of a test.
const TC_OWN_ENV_KEYS = new Set(['TC_INVOKED_BY', 'TC_NODE_PRELOAD_ACTIVE']);
// Recorded when a test lists the environment; tc turns it into the list of variable names.
const ENV_NAMES_KEY = 'tc:env-names';
// Recorded instead when the listing is the one the `debug` package makes: only DEBUG_* names.
const DEBUG_ENV_NAMES_KEY = `${ENV_NAMES_KEY}:DEBUG_`;
const IGNORED_ENV_KEYS = new Set([
  'then',
  'toJSON',
  'valueOf',
  'toString',
  'constructor',
  '__proto__',
  'hasOwnProperty',
  'isPrototypeOf',
  'propertyIsEnumerable',
  'toLocaleString',
  'VITEST_WORKER_ID',
  'VITEST_POOL_ID',
]);

function getHookState() {
  let state = globalThis[HOOK_KEY];
  if (state) {
    return state;
  }
  const req = createRequire(__filename);
  const cjsFs = req('node:fs');
  const cjsFsp = req('node:fs/promises');
  state = {
    rawEnv: process.env,
    cjsFs,
    cjsFsp,
    origFs: {
      realpathSync: cjsFs.realpathSync.bind(cjsFs),
      readFileSync: cjsFs.readFileSync.bind(cjsFs),
      mkdirSync: cjsFs.mkdirSync.bind(cjsFs),
      writeFileSync: cjsFs.writeFileSync.bind(cjsFs),
      appendFileSync: cjsFs.appendFileSync.bind(cjsFs),
      renameSync: cjsFs.renameSync.bind(cjsFs),
    },
    realpathCache: new Map(),
    fsHooked: false,
    envHooked: false,
    cpHooked: false,
    wtHooked: false,
    netHooked: false,
    cpDepth: 0,
    netDepth: 0,
    inspectorMod: null,
    session: null,
    profilerEnabled: false,
    coverageStarted: false,
    active: null,
  };
  globalThis[HOOK_KEY] = state;
  return state;
}

const state = getHookState();

function realpathSafe(p) {
  const cached = state.realpathCache.get(p);
  if (cached !== undefined) {
    return cached;
  }
  try {
    const resolved = state.origFs.realpathSync(p);
    state.realpathCache.set(p, resolved);
    return resolved;
  } catch {
    return path.resolve(p);
  }
}

function resolveWithMissingAncestor(absPath) {
  const cached = state.realpathCache.get(absPath);
  if (cached !== undefined) {
    return cached;
  }
  try {
    const resolved = state.origFs.realpathSync(absPath);
    state.realpathCache.set(absPath, resolved);
    return resolved;
  } catch {
    const tail = [];
    let cur = absPath;
    for (;;) {
      const parent = path.dirname(cur);
      if (parent === cur) {
        return absPath;
      }
      tail.unshift(path.basename(cur));
      cur = parent;
      try {
        const realBase = state.origFs.realpathSync(cur);
        state.realpathCache.set(cur, realBase);
        return path.join(realBase, ...tail);
      } catch {
        // Keep walking up until an existing ancestor is found.
      }
    }
  }
}

function toPathString(rawArg) {
  if (typeof rawArg === 'string') {
    if (rawArg.startsWith('file://')) {
      try {
        return fileURLToPath(rawArg);
      } catch {
        return null;
      }
    }
    return rawArg;
  }
  if (rawArg instanceof URL) {
    if (rawArg.protocol !== 'file:') {
      return null;
    }
    try {
      return fileURLToPath(rawArg);
    } catch {
      return null;
    }
  }
  if (Buffer.isBuffer(rawArg)) {
    return rawArg.toString('utf8');
  }
  return null;
}

function isExcludedPath(rp, repoRoot, runtimeDir) {
  if (rp !== repoRoot && !rp.startsWith(repoRoot + path.sep)) {
    return true;
  }
  if (rp.endsWith(`${path.sep}node_modules`) || rp.includes(`${path.sep}node_modules${path.sep}`)) {
    return true;
  }
  if (rp.endsWith(`${path.sep}.git`) || rp.includes(`${path.sep}.git${path.sep}`)) {
    return true;
  }
  if (runtimeDir && (rp === runtimeDir || rp.startsWith(runtimeDir + path.sep))) {
    return true;
  }
  return false;
}

const SELF_FILE = __filename;
const SELF_NAME = path.basename(SELF_FILE);
const VITE_NODE_DIR = `${path.sep}node_modules${path.sep}vite-node${path.sep}`;

// Vitest 3 loads modules in the worker through vite-node, which checks with existsSync that
// each imported file exists. That is module loading, tracked through coverage, not a read by
// the test: without this, every imported module would count as read, executed or not.
// Vitest 4 and later load modules another way, so only Vitest 3 pays for the check.
const vitestMajor = Number.parseInt(process.env.TESTCACHE_VITEST_VERSION || '', 10);
const viteNodeLoadsModules = Number.isNaN(vitestMajor) || vitestMajor < 4;

// The caller is read from the raw call sites, a few frames deep. Asking for `.stack` as text
// made Vitest format the whole trace through its source maps on every first read of a path,
// which cost more than everything else these hooks do.
function calledFromViteNode() {
  if (!viteNodeLoadsModules) {
    return false;
  }
  const prepare = Error.prepareStackTrace;
  const limit = Error.stackTraceLimit;
  let sites;
  try {
    Error.prepareStackTrace = (_err, callSites) => callSites;
    Error.stackTraceLimit = 8;
    sites = new Error().stack;
  } finally {
    Error.prepareStackTrace = prepare;
    Error.stackTraceLimit = limit;
  }
  if (!Array.isArray(sites)) {
    return false;
  }
  for (const site of sites) {
    const file = site.getFileName() || '';
    if (file.includes(SELF_FILE) || file.endsWith(SELF_NAME)) {
      continue;
    }
    return file.includes(VITE_NODE_DIR);
  }
  return false;
}

function recordFsPath(rawArg) {
  const active = state.active;
  if (!active) {
    return;
  }
  const p = toPathString(rawArg);
  if (!p) {
    return;
  }
  const cacheKey = path.isAbsolute(p) ? p : `${process.cwd()}\0${p}`;
  if (active.seenRawPaths.has(cacheKey)) {
    return;
  }
  // Not marked as seen: the test may still read the same path itself later.
  if (calledFromViteNode()) {
    return;
  }
  active.seenRawPaths.add(cacheKey);
  if (p.includes('/node_modules/') || p.includes('\\node_modules\\')) {
    return;
  }
  const abs = path.isAbsolute(p) ? path.normalize(p) : path.resolve(p);
  const rp = resolveWithMissingAncestor(abs);
  if (isExcludedPath(rp, active.repoRoot, active.runtimeDir)) {
    return;
  }
  active.fsPaths.add(rp);
}

// mirrorFunction makes a hook indistinguishable from the function it replaces: same name,
// length, prototype chain and own properties. The properties matter: util.promisify reads
// util.promisify.custom (exec, execFile, fs.exists) and an internal argument-names symbol
// (dns.lookup, fs.read) from the function, and without them it resolves to another shape.
// A custom promisified form calls Node internals instead of the hooked function, so it is
// wrapped to make the same record first: recordCall gets the arguments of the call.
function mirrorFunction(hook, orig, recordCall) {
  for (const key of Reflect.ownKeys(orig)) {
    if (key === 'prototype' || key === 'arguments' || key === 'caller') {
      continue;
    }
    const desc = Object.getOwnPropertyDescriptor(orig, key);
    if (key === promisify.custom && desc.value === orig) {
      // Node marks a promisified function as its own promisified form.
      desc.value = hook;
    } else if (key === promisify.custom && typeof desc.value === 'function') {
      const origCustom = desc.value;
      desc.value = mirrorFunction(
        function tcPromisifiedHook(...args) {
          recordCall(args);
          return origCustom.apply(this, args);
        },
        origCustom,
        recordCall,
      );
    }
    try {
      Object.defineProperty(hook, key, desc);
    } catch {
      // A property that cannot be mirrored is left as it is.
    }
  }
  Object.setPrototypeOf(hook, Object.getPrototypeOf(orig));
  return hook;
}

function installFsHooks() {
  if (state.fsHooked) {
    return;
  }
  const fsMethods = [
    'readFile',
    'readFileSync',
    'readdir',
    'readdirSync',
    'stat',
    'statSync',
    'lstat',
    'lstatSync',
    'exists',
    'existsSync',
    'access',
    'accessSync',
    'createReadStream',
    'opendir',
    'opendirSync',
  ];
  for (const name of fsMethods) {
    const orig = state.cjsFs[name];
    if (typeof orig !== 'function') {
      continue;
    }
    state.cjsFs[name] = mirrorFunction(
      function tcFsHook(pathArg, ...rest) {
        recordFsPath(pathArg);
        return orig.call(this, pathArg, ...rest);
      },
      orig,
      (args) => recordFsPath(args[0]),
    );
  }

  const fspMethods = ['readFile', 'readdir', 'stat', 'lstat', 'access', 'opendir'];
  for (const name of fspMethods) {
    const orig = state.cjsFsp[name];
    if (typeof orig !== 'function') {
      continue;
    }
    state.cjsFsp[name] = mirrorFunction(
      function tcFspHook(pathArg, ...rest) {
        recordFsPath(pathArg);
        return orig.call(this, pathArg, ...rest);
      },
      orig,
      (args) => recordFsPath(args[0]),
    );
  }

  syncBuiltinESMExports();
  state.fsHooked = true;
}

const debugEntrySuffix = path.join('node_modules', 'debug', 'src', 'node.js');
const debugListings = new Map();

// The `debug` package, a dependency of a large part of npm, runs
//   Object.keys(process.env).filter(key => /^debug_/i.test(key))
// when it loads, to find its DEBUG_* options. Counted as a listing of the whole environment,
// it made every test that loads it miss whenever any variable appeared or went away: a git
// hook, another terminal or an agent never has the same set. A listing is narrowed to the
// DEBUG_* names only when it is made directly by that file of an installed `debug`, and the
// file's own text shows that filter and no other listing of the environment.
function listedByDebugPackage() {
  const prepare = Error.prepareStackTrace;
  const limit = Error.stackTraceLimit;
  let sites;
  try {
    Error.prepareStackTrace = (_err, callSites) => callSites;
    Error.stackTraceLimit = 6;
    sites = new Error().stack;
  } finally {
    Error.prepareStackTrace = prepare;
    Error.stackTraceLimit = limit;
  }
  if (!Array.isArray(sites)) {
    return false;
  }
  // The frames are this function, the proxy trap, Object.keys (no file) and the caller.
  const caller = sites.find((site) => {
    const file = site.getFileName();
    return file && !file.includes(SELF_FILE) && !file.endsWith(SELF_NAME);
  });
  const file = toPathString(caller?.getFileName() || '');
  if (!file || !file.endsWith(path.sep + debugEntrySuffix)) {
    return false;
  }
  let verdict = debugListings.get(file);
  if (verdict === undefined) {
    try {
      const source = state.origFs.readFileSync(file, 'utf8');
      // Whole-environment uses: passed to a function, spread, or walked with for...in.
      const passedWhole = source.split('(process.env)').length - 1;
      const otherListing = source.includes('...process.env') || /\bin\s+process\.env\b/.test(source);
      verdict =
        passedWhole === 1 &&
        !otherListing &&
        source.includes('Object.keys(process.env).filter(') &&
        source.includes('/^debug_/i.test(key)');
    } catch {
      verdict = false;
    }
    debugListings.set(file, verdict);
  }
  return verdict;
}

function installEnvHook() {
  if (state.envHooked) {
    return;
  }
  const rawEnv = state.rawEnv;
  const recordEnvKey = (prop) => {
    const active = state.active;
    if (!active || typeof prop !== 'string') {
      return;
    }
    if (prop.startsWith('TESTCACHE_') || TC_OWN_ENV_KEYS.has(prop) || IGNORED_ENV_KEYS.has(prop)) {
      return;
    }
    active.envKeys.add(prop);
  };
  // Listing the environment (Object.keys, for...in, the first half of a spread) makes the
  // engine ask for the descriptor of every key in turn. That reveals names, not values: the
  // `debug` package does it on load to find DEBUG_* variables, and counting each of those
  // descriptor checks as a read made the whole environment an input of every test that
  // loads it. A descriptor request that continues a listing is therefore not a read; the
  // value still is when the code goes on to get it (a spread or Object.entries gets every
  // key, so those record everything). A listing only stays open for the current tick.
  const deferTick = typeof queueMicrotask === 'function' ? queueMicrotask : (fn) => Promise.resolve().then(fn);
  let listing = null;
  const continuesListing = (prop) => {
    if (!listing || listing.keys[listing.next] !== prop) {
      listing = null;
      return false;
    }
    listing.next++;
    if (listing.next >= listing.keys.length) listing = null;
    return true;
  };
  const envProxy = new Proxy(rawEnv, {
    get(target, prop) {
      recordEnvKey(prop);
      return Reflect.get(target, prop, target);
    },
    has(target, prop) {
      recordEnvKey(prop);
      return Reflect.has(target, prop);
    },
    getOwnPropertyDescriptor(target, prop) {
      if (!continuesListing(prop)) recordEnvKey(prop);
      return Reflect.getOwnPropertyDescriptor(target, prop);
    },
    set(target, prop, value) {
      return Reflect.set(target, prop, value);
    },
    deleteProperty(target, prop) {
      return Reflect.deleteProperty(target, prop);
    },
    defineProperty(target, prop, desc) {
      return Reflect.defineProperty(target, prop, desc);
    },
    ownKeys(target) {
      const keys = Reflect.ownKeys(target);
      // Whatever the code does with the names, it now depends on which variables exist.
      if (state.active) state.active.envKeys.add(listedByDebugPackage() ? DEBUG_ENV_NAMES_KEY : ENV_NAMES_KEY);
      const opened = { keys, next: 0 };
      listing = keys.length > 0 ? opened : null;
      deferTick(() => {
        if (listing === opened) listing = null;
      });
      return keys;
    },
  });
  Object.defineProperty(process, 'env', {
    value: envProxy,
    configurable: true,
    writable: true,
    enumerable: true,
  });
  syncBuiltinESMExports();
  state.envHooked = true;
}

function recordUncacheable(reason) {
  const active = state.active;
  if (!active || !reason) {
    return;
  }
  if (!active.uncacheableReasons.includes(reason)) {
    active.uncacheableReasons.push(reason);
  }
}

function recordNetworkAccess(target, host, hasPort) {
  const active = state.active;
  if (!active || !target) {
    return;
  }
  const prefix = 'network access: ';
  const reason = `${prefix}${target}`;
  if (hasPort && host) {
    const bare = `${prefix}${host}`;
    const idx = active.uncacheableReasons.indexOf(bare);
    if (idx !== -1) {
      if (active.uncacheableReasons.includes(reason)) {
        active.uncacheableReasons.splice(idx, 1);
      } else {
        active.uncacheableReasons[idx] = reason;
      }
      return;
    }
  } else if (!hasPort && host) {
    const hostPrefix = `${prefix}${host}:`;
    if (active.uncacheableReasons.some((r) => r.startsWith(hostPrefix))) {
      return;
    }
  }
  recordUncacheable(reason);
}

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

function installChildProcessHooks() {
  if (state.cpHooked) {
    return;
  }
  const req = createRequire(__filename);
  const cjsCp = req('node:child_process');
  const methods = ['spawn', 'spawnSync', 'exec', 'execSync', 'execFile', 'execFileSync', 'fork'];
  for (const name of methods) {
    const orig = cjsCp[name];
    if (typeof orig !== 'function') {
      continue;
    }
    const recordSpawn = (args) => {
      if (state.cpDepth === 0) {
        recordUncacheable(`spawned a process: ${formatProcessTarget(args[0])}`);
      }
    };
    cjsCp[name] = mirrorFunction(
      function tcChildProcessHook(...args) {
        recordSpawn(args);
        state.cpDepth++;
        try {
          return orig.apply(this, args);
        } finally {
          state.cpDepth--;
        }
      },
      orig,
      recordSpawn,
    );
  }
  syncBuiltinESMExports();
  state.cpHooked = true;
}

const nodeModulesSegment = `${path.sep}node_modules${path.sep}`;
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
    real = state.origFs.realpathSync(file);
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

function installWorkerThreadsHooks() {
  if (state.wtHooked) {
    return;
  }
  const req = createRequire(__filename);
  const cjsWt = req('node:worker_threads');
  const OrigWorker = cjsWt.Worker;
  if (typeof OrigWorker === 'function') {
    cjsWt.Worker = new Proxy(OrigWorker, {
      construct(target, args, newTarget) {
        if (!isInstalledLoggerTransport(args)) {
          const desc = args[1]?.eval ? '[eval]' : formatProcessTarget(args[0]);
          recordUncacheable(`spawned a process: ${desc}`);
        }
        return Reflect.construct(target, args, newTarget);
      },
    });
  }
  syncBuiltinESMExports();
  state.wtHooked = true;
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
function installNativeConnectHooks() {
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
        recordNetworkAccess(`${address}:${port}`, String(address), true);
        return orig.apply(this, arguments);
      };
    }
    const origPipeConnect = pipeProto.connect;
    pipeProto.connect = function tcNativePipeConnect(connectReq, address) {
      recordNetworkAccess(String(address), '', false);
      return origPipeConnect.apply(this, arguments);
    };
    return true;
  } catch {
    return false;
  } finally {
    process.noDeprecation = quiet;
  }
}

function installNetworkHooks() {
  if (state.netHooked) {
    return;
  }
  const req = createRequire(__filename);
  const cjsNet = req('node:net');
  const nativeConnects = installNativeConnectHooks();
  const origConnect = cjsNet.Socket?.prototype?.connect;
  if (typeof origConnect === 'function') {
    const recordConnect = (args) => {
      if (nativeConnects) return;
      const info = extractNetConnectTarget(args);
      recordNetworkAccess(info.target, info.host, info.hasPort);
    };
    cjsNet.Socket.prototype.connect = mirrorFunction(
      function tcNetConnectHook(...args) {
        recordConnect(args);
        state.netDepth++;
        try {
          return origConnect.apply(this, args);
        } finally {
          state.netDepth--;
        }
      },
      origConnect,
      recordConnect,
    );
  }

  const cjsDgram = req('node:dgram');
  const origDgramSend = cjsDgram.Socket?.prototype?.send;
  if (typeof origDgramSend === 'function') {
    const recordSend = (args) => {
      const info = extractDgramSendTarget(args);
      recordNetworkAccess(info.target, info.host, info.hasPort);
    };
    cjsDgram.Socket.prototype.send = mirrorFunction(
      function tcDgramSendHook(...args) {
        recordSend(args);
        return origDgramSend.apply(this, args);
      },
      origDgramSend,
      recordSend,
    );
  }
  const origDgramConnect = cjsDgram.Socket?.prototype?.connect;
  if (typeof origDgramConnect === 'function') {
    const recordDgramConnect = (args) => {
      const info = extractDgramConnectTarget(args);
      recordNetworkAccess(info.target, info.host, info.hasPort);
    };
    cjsDgram.Socket.prototype.connect = mirrorFunction(
      function tcDgramConnectHook(...args) {
        recordDgramConnect(args);
        return origDgramConnect.apply(this, args);
      },
      origDgramConnect,
      recordDgramConnect,
    );
  }

  const cjsDns = req('node:dns');
  const cjsDnsPromises = req('node:dns/promises');
  const wrapLookup = (obj) => {
    if (!obj || typeof obj.lookup !== 'function') {
      return;
    }
    const orig = obj.lookup;
    const recordLookup = (args) => {
      if (state.netDepth === 0 && args[0]) {
        const host = String(args[0]);
        recordNetworkAccess(host, host, false);
      }
    };
    obj.lookup = mirrorFunction(
      function tcDnsLookupHook(hostname, ...rest) {
        recordLookup([hostname]);
        return orig.call(this, hostname, ...rest);
      },
      orig,
      recordLookup,
    );
  };
  wrapLookup(cjsDns);
  wrapLookup(cjsDnsPromises);
  if (cjsDns.promises && cjsDns.promises !== cjsDnsPromises) {
    wrapLookup(cjsDns.promises);
  }

  syncBuiltinESMExports();
  state.netHooked = true;
}

function hookSnapshotEnvironment(snapEnv) {
  if (!snapEnv || snapEnv.__tcHooked) {
    return;
  }
  if (typeof snapEnv.readSnapshotFile === 'function') {
    const origRead = snapEnv.readSnapshotFile;
    snapEnv.readSnapshotFile = function tcReadSnapshotFile(filepath, ...rest) {
      recordFsPath(filepath);
      return origRead.call(this, filepath, ...rest);
    };
  }
  if (typeof snapEnv.resolveRawPath === 'function') {
    const origResolve = snapEnv.resolveRawPath;
    snapEnv.resolveRawPath = async function tcResolveRawPath(testPath, rawPath, ...rest) {
      const resolved = await origResolve.call(this, testPath, rawPath, ...rest);
      recordFsPath(resolved);
      return resolved;
    };
  }
  snapEnv.__tcHooked = true;
}

const rawEnv = state.rawEnv;
const coverageDir = rawEnv.TESTCACHE_COVERAGE_DIR;

// Reports a problem to tc's run log: one JSON line in the file tc reads when Vitest exits.
// Every worker writes its own; tc merges the repeats. Written with the unhooked fs, so it is
// never an input of the test.
function reportTcEvent(level, code, msg, attrs) {
  const file = rawEnv.TESTCACHE_EVENTS_FILE;
  if (!file) return;
  try {
    state.origFs.appendFileSync(file, `${JSON.stringify({ level, component: 'js.worker', code, msg, attrs })}\n`);
  } catch {
    // The run log is best effort: a test never fails because of it.
  }
}

function errorText(err) {
  return String(err?.message || err);
}
const repoRoot = realpathSafe(rawEnv.TESTCACHE_REPO_ROOT || process.cwd());
const runtimeDir = rawEnv.TESTCACHE_RUNTIME_DIR ? realpathSafe(rawEnv.TESTCACHE_RUNTIME_DIR) : '';

// JSON files listed in trackJson: file -> the reads made of it. wrapper.config.mjs serves each
// of them through this function, so a test depends on the keys it saw and not on the file.
const JSON_READ_LIMIT = 1000;
const JSON_WHOLE = '*';

function noteJsonRead(file, op, keys) {
  const reads = state.active?.jsonReads.get(file);
  if (!reads || reads.has(JSON_WHOLE)) {
    return;
  }
  reads.add(op + JSON.stringify(keys));
  if (reads.size > JSON_READ_LIMIT) {
    reads.clear();
    reads.add(JSON_WHOLE);
  }
}

// Every way to look at an object goes through one of these traps. A missing key is noted
// too: the test saw that it was not there. Children are replaced by their proxies inside
// the parent, so identity is stable and a frozen object still answers with its own values.
function followJson(file, value, keys) {
  if (value === null || typeof value !== 'object') {
    return value;
  }
  for (const key of Object.keys(value)) {
    value[key] = followJson(file, value[key], [...keys, key]);
  }
  const noteKey = (key) => {
    if (typeof key === 'string') {
      noteJsonRead(file, 'g', [...keys, key]);
    }
  };
  return new Proxy(value, {
    get(target, key, receiver) {
      noteKey(key);
      return Reflect.get(target, key, receiver);
    },
    has(target, key) {
      noteKey(key);
      return Reflect.has(target, key);
    },
    getOwnPropertyDescriptor(target, key) {
      noteKey(key);
      return Reflect.getOwnPropertyDescriptor(target, key);
    },
    ownKeys(target) {
      noteJsonRead(file, 'k', keys);
      return Reflect.ownKeys(target);
    },
  });
}

globalThis[Symbol.for('testcache.followJson')] = (file, value) => {
  if (!state.active) {
    return value;
  }
  if (!state.active.jsonReads.has(file)) {
    state.active.jsonReads.set(file, new Set());
  }
  return followJson(file, value, []);
};

state.active = {
  jsonReads: new Map(),
  fsPaths: new Set(),
  seenRawPaths: new Set(),
  envKeys: new Set(),
  uncacheableReasons: [],
  repoRoot,
  runtimeDir,
};

// A hook that cannot be installed means this runtime is not the Node that tc knows. The test
// still has to run: what it reads may go unseen, so its pass is not cached.
for (const install of [
  installFsHooks,
  installEnvHook,
  installChildProcessHooks,
  installWorkerThreadsHooks,
  installNetworkHooks,
]) {
  try {
    install();
  } catch (err) {
    state.active.uncacheableReasons.push(`tc could not hook this runtime (${err?.message || err})`);
    reportTcEvent('warn', 'hook_install_failed', 'tc could not hook this runtime; its passing files are not cached', {
      hook: install.name,
      error: errorText(err),
      node: process.version,
    });
  }
}
hookSnapshotEnvironment(globalThis.__vitest_worker__?.config?.snapshotOptions?.snapshotEnvironment);
beforeEach(() => {
  const snapEnv =
    expect.getState()?.snapshotState?.environment ||
    globalThis.__vitest_worker__?.config?.snapshotOptions?.snapshotEnvironment;
  hookSnapshotEnvironment(snapEnv);
});

let covStarted = false;
try {
  if (coverageDir && rawEnv.TESTCACHE_DISABLE_V8_COVERAGE !== '1') {
    if (!state.inspectorMod) {
      state.inspectorMod = await import('node:inspector/promises');
    }
    if (!state.session) {
      state.session = new state.inspectorMod.Session();
      state.session.connect();
    }
    if (!state.profilerEnabled) {
      await state.session.post('Profiler.enable');
      state.profilerEnabled = true;
    }
    if (!state.coverageStarted) {
      await state.session.post('Profiler.startPreciseCoverage', {
        callCount: false,
        detailed: false,
      });
      state.coverageStarted = true;
    } else {
      await state.session.post('Profiler.takePreciseCoverage');
    }
    covStarted = true;
  }
} catch (err) {
  covStarted = false;
  reportTcEvent('warn', 'coverage_unavailable', 'V8 coverage could not start; tc keys these files on their static imports', {
    error: errorText(err),
  });
  if (state.session) {
    try {
      state.session.disconnect();
    } catch {}
    state.session = null;
    state.profilerEnabled = false;
    state.coverageStarted = false;
  }
}

function normalizeScriptPath(rawUrl) {
  if (
    !rawUrl ||
    rawUrl.startsWith('node:') ||
    rawUrl.startsWith('data:') ||
    rawUrl.startsWith('vitest:') ||
    rawUrl.startsWith('wasm:')
  ) {
    return null;
  }
  if (rawUrl.includes('/node_modules/') || rawUrl.includes('\\node_modules\\')) {
    return null;
  }
  let p = rawUrl;
  if (p.startsWith('file://')) {
    try {
      p = fileURLToPath(p);
    } catch {
      return null;
    }
  }
  const qIdx = p.indexOf('?');
  if (qIdx !== -1) p = p.slice(0, qIdx);
  const hIdx = p.indexOf('#');
  if (hIdx !== -1) p = p.slice(0, hIdx);
  if (!path.isAbsolute(p)) {
    return null;
  }
  if (p.includes(`${path.sep}node_modules${path.sep}`)) {
    return null;
  }
  // A Vite virtual module ("\0virtual:x"), which Vitest 3 reports under the project root. It
  // is no file: its code comes from the config's plugins, already part of the key.
  if (p.includes('\0') || p.includes('__x00__')) {
    return null;
  }
  // Symlinks are resolved by tc after the run, once per module for the whole suite. Doing it
  // here made every worker resolve the same thousands of modules again, one system call per
  // path segment, and that was most of what this file cost.
  return p;
}

function isLoadedScript(script) {
  return (script.functions || []).some((fn) => (fn.ranges || []).some((r) => r.count > 0));
}

function isExecutedScript(script) {
  const fns = script.functions || [];
  if (fns.length === 0) {
    return false;
  }
  let maxEnd = 0;
  for (const fn of fns) {
    for (const r of fn.ranges || []) {
      if (r.endOffset > maxEnd) maxEnd = r.endOffset;
    }
  }
  const isOuterWrapper = (fn) => {
    if (fn.functionName !== '') return false;
    const ranges = fn.ranges || [];
    return ranges.length > 0 && ranges.every((r) => r.startOffset <= 20 && r.endOffset >= maxEnd - 2);
  };

  const innerFns = fns.filter((fn) => !isOuterWrapper(fn));
  if (innerFns.length > 0) {
    return innerFns.some((fn) => (fn.ranges || []).some((r) => r.count > 0));
  }
  return fns.some((fn) => (fn.ranges || []).some((r) => r.count > 0));
}

afterAll(async () => {
  const snapState = expect.getState()?.snapshotState;
  if (snapState?.snapshotPath) {
    recordFsPath(snapState.snapshotPath);
  }
  const active = state.active;
  state.active = null;
  if (!coverageDir) {
    return;
  }

  let result = [];
  let hasCoverage = false;
  if (covStarted && state.session) {
    try {
      const taken = await state.session.post('Profiler.takePreciseCoverage');
      result = taken?.result || [];
      hasCoverage = true;
    } catch (err) {
      hasCoverage = false;
      reportTcEvent('warn', 'coverage_unavailable', 'V8 coverage could not be read; tc keys these files on their static imports', {
        error: errorText(err),
      });
    }
  }

  const rawTestPath = expect.getState()?.testPath || globalThis.__vitest_worker__?.filepath;
  if (!rawTestPath) {
    return;
  }
  const testPath = realpathSafe(rawTestPath);

  // executed: a function of the module ran, so the test depends on its code.
  // loaded: the module was evaluated at all; tc looks up its bare imports and vi.mock calls.
  const executed = new Set();
  const loaded = new Set();
  if (hasCoverage) {
    for (const script of result) {
      const filePath = normalizeScriptPath(script.url);
      if (!filePath || filePath === testPath) {
        continue;
      }
      // "file.json?raw" and the like are other modules made from the same file, which
      // followJson does not serve.
      if (script.url.includes('?') && active?.jsonReads.has(filePath)) {
        active.jsonReads.set(filePath, new Set([JSON_WHOLE]));
      }
      if (isLoadedScript(script)) {
        loaded.add(filePath);
      }
      if (isExecutedScript(script)) {
        executed.add(filePath);
      }
    }
  }

  const fsReads = [];
  if (active) {
    for (const p of active.fsPaths) {
      if (p !== testPath) {
        fsReads.push(p);
      }
    }
  }
  fsReads.sort();

  const jsonReads = active ? Object.fromEntries([...active.jsonReads].map(([file, reads]) => [file, [...reads]])) : {};
  const envReads = active ? Array.from(active.envKeys).sort() : [];
  const uncacheableReason =
    active && active.uncacheableReasons.length > 0 ? active.uncacheableReasons.join('; ') : '';

  // One file can run in several projects, each with its own reads. The project name keeps
  // those records apart; a run with no projects hashes the path alone, as before.
  const projectName = globalThis.__vitest_worker__?.ctx?.projectName || '';
  const hash = crypto.createHash('sha256').update(`${projectName}\0${testPath}`).digest('hex').slice(0, 24);
  const outPath = path.join(coverageDir, `${hash}.json`);
  const tmpPath = `${outPath}.${process.pid}.tmp`;
  state.origFs.mkdirSync(coverageDir, { recursive: true });
  state.origFs.writeFileSync(
    tmpPath,
    JSON.stringify({
      testPath,
      hasCoverage,
      executedFiles: Array.from(executed).sort(),
      loadedFiles: Array.from(loaded).sort(),
      fsReads,
      envReads,
      ...(Object.keys(jsonReads).length > 0 ? { jsonReads } : {}),
      ...(uncacheableReason ? { uncacheableReason } : {}),
    }),
  );
  state.origFs.renameSync(tmpPath, outPath);
});


};
