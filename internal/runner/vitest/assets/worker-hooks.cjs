// The hooks a Vitest worker runs under tc. They record what each test file executed and
// read, and write one record per (project, file) into TESTCACHE_COVERAGE_DIR. tc-preload.cjs
// installs them before anything of the project runs; the setup file then connects them to
// Vitest's own hooks.
const crypto = require('node:crypto');
const { createRequire } = require('node:module');
const path = require('node:path');
const { fileURLToPath, pathToFileURL } = require('node:url');
const common = require('./hooks-common.cjs');
const { installFsHooks } = require('./hooks-fs.cjs');
const guard = require('./hooks-guard.cjs');
const { installEnvHook } = require('./hooks-env.cjs');

const { existedBeforeRun, toPathString, callSites, callerFiles, isProjectCodeFile, NODE_MODULES } = common;

const HOOK_KEY = Symbol.for('testcache.workerHooks');
// tc's hooks must not fail a test run whose hookTimeout is short.
const HOOK_TIMEOUT_MS = 600000;
// The phases of a test file's worker. Outside `test`, Vitest's own code reads files and
// variables too, so a read counts only when project code is on the stack.
const PHASE_PRELOAD = 'preload';
const PHASE_TEST = 'test';
const PHASE_LATE = 'late';
const STACK_DEPTH = 30;
const BUILTIN_PATH_KINDS = ['read', 'exists', 'mode', 'list', 'tree', 'link'];

function getHookState() {
  let state = globalThis[HOOK_KEY];
  if (state) {
    return state;
  }
  const fs = createRequire(__filename)('node:fs');
  state = {
    rawEnv: process.env,
    origFs: {
      realpathSync: fs.realpathSync.bind(fs),
      readFileSync: fs.readFileSync.bind(fs),
      mkdirSync: fs.mkdirSync.bind(fs),
      writeFileSync: fs.writeFileSync.bind(fs),
      appendFileSync: fs.appendFileSync.bind(fs),
      renameSync: fs.renameSync.bind(fs),
    },
    realpathCache: new Map(),
    installed: new Set(),
    failures: [],
    inspectorMod: null,
    session: null,
    profilerEnabled: false,
    coverageStarted: false,
    preloaded: false,
    phase: PHASE_TEST,
    active: null,
  };
  globalThis[HOOK_KEY] = state;
  return state;
}

const state = getHookState();
const rawEnv = state.rawEnv;
const coverageDir = rawEnv.TESTCACHE_COVERAGE_DIR;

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


const repoRoot = realpathSafe(rawEnv.TESTCACHE_REPO_ROOT || process.cwd());
const runtimeDir = rawEnv.TESTCACHE_RUNTIME_DIR ? realpathSafe(rawEnv.TESTCACHE_RUNTIME_DIR) : '';

function newRecord() {
  return {
    jsonReads: new Map(),
    paths: Object.fromEntries(BUILTIN_PATH_KINDS.map((kind) => [kind, new Set()])),
    present: new Set(),
    seenRawPaths: new Set(),
    envKeys: new Set(),
    uncacheableReasons: [...state.failures],
    executed: new Set(),
    loaded: new Set(),
    hasCoverage: false,
    // Set while code may still run that no record of tc's would see.
    assumeExecuted: false,
    testPath: '',
    written: false,
  };
}

const within = (dir, p) => p === dir || p.startsWith(dir + path.sep);

function isExcludedPath(rp) {
  return !within(repoRoot, rp) || `${rp}${path.sep}`.includes(NODE_MODULES) || (runtimeDir !== '' && within(runtimeDir, rp));
}

const VITE_NODE_DIR = `${path.sep}node_modules${path.sep}vite-node${path.sep}`;

// Vitest 3 loads modules in the worker through vite-node, which checks with existsSync that
// each imported file exists. That is module loading, tracked through coverage, not a read by
// the test: without this, every imported module would count as read, executed or not.
// Vitest 4 and later load modules another way, so only Vitest 3 pays for the check.
const vitestMajor = Number.parseInt(rawEnv.TESTCACHE_VITEST_VERSION || '', 10);
const viteNodeLoadsModules = Number.isNaN(vitestMajor) || vitestMajor < 4;

function calledFromViteNode() {
  if (!viteNodeLoadsModules) {
    return false;
  }
  for (const site of callSites(10)) {
    const file = site.getFileName() || '';
    if (file && !file.includes(__dirname + path.sep)) {
      return file.includes(VITE_NODE_DIR);
    }
  }
  return false;
}

const projectOnStack = () => callerFiles(STACK_DEPTH).some(isProjectCodeFile);

const GIT_DIR = `${path.sep}.git`;

function recordPath(kind, rawArg) {
  const active = state.active;
  if (!active) {
    return;
  }
  const p = toPathString(rawArg);
  if (!p) {
    return;
  }
  const cacheKey = `${kind}\0${path.isAbsolute(p) ? p : `${process.cwd()}\0${p}`}`;
  if (active.seenRawPaths.has(cacheKey)) {
    return;
  }
  // Not marked as seen: the test may still read the same path itself later.
  if (calledFromViteNode() || (state.phase !== PHASE_TEST && !projectOnStack())) {
    return;
  }
  active.seenRawPaths.add(cacheKey);
  if (p.includes(NODE_MODULES)) {
    return;
  }
  const abs = path.resolve(p);
  const rp = resolveWithMissingAncestor(abs);
  // A path that leads through a symlink depends on where the link points, even when the
  // target is outside the repository.
  if ((rp !== abs || kind === 'link') && !abs.includes(NODE_MODULES)) {
    active.paths.link.add(abs);
  }
  if (!isExcludedPath(rp)) {
    // Looking for .git says that it is there, not what changes inside it.
    const probesGit = kind === 'exists' && `${rp}${path.sep}`.includes(`${GIT_DIR}${path.sep}`);
    active.paths[probesGit ? 'mode' : kind].add(rp);
    if (!active.present.has(rp) && existedBeforeRun(rp)) active.present.add(rp);
  }
  writeLate();
}

function recordEnvKey(key) {
  const active = state.active;
  if (!active || active.envKeys.has(key) || (state.phase !== PHASE_TEST && !projectOnStack())) {
    return;
  }
  active.envKeys.add(key);
  writeLate();
}

function recordUncacheable(reason) {
  const active = state.active;
  if (!active || !reason || (state.phase === PHASE_PRELOAD && !projectOnStack())) {
    return;
  }
  if (!active.uncacheableReasons.includes(reason)) {
    active.uncacheableReasons.push(reason);
    writeLate();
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
function hookSnapshotEnvironment(snapEnv) {
  if (!snapEnv || snapEnv.__tcHooked) {
    return;
  }
  if (typeof snapEnv.readSnapshotFile === 'function') {
    const origRead = snapEnv.readSnapshotFile;
    snapEnv.readSnapshotFile = function tcReadSnapshotFile(filepath, ...rest) {
      recordPath('read', filepath);
      return origRead.call(this, filepath, ...rest);
    };
  }
  if (typeof snapEnv.resolveRawPath === 'function') {
    const origResolve = snapEnv.resolveRawPath;
    snapEnv.resolveRawPath = async function tcResolveRawPath(testPath, rawPath, ...rest) {
      const resolved = await origResolve.call(this, testPath, rawPath, ...rest);
      recordPath('read', resolved);
      return resolved;
    };
  }
  snapEnv.__tcHooked = true;
}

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


// A CommonJS module loaded by Node has no getters that would show a constant being read, so
// loading it is depending on it. Node does not list one that was imported in require.cache.
const COMMONJS_FILE = /\.c[jt]s$/;
const requireCache = createRequire(__filename).cache;

// "file?raw", "?url" and "?inline" are modules made from the bytes of the file.
const CONTENT_QUERY = /[?&](?:raw|url|inline)(?:[&=#]|$)/;

function addCoverage(active, scripts) {
  for (const script of scripts) {
    const filePath = normalizeScriptPath(script.url);
    if (!filePath || filePath === active.testPath) {
      continue;
    }
    // "file.json?raw" and the like are other modules made from the same file, which
    // followJson does not serve. The "?" of such a module is escaped in a file URL.
    const moduleId = toPathString(script.url) || script.url;
    if (moduleId.includes('?') && active.jsonReads.has(filePath)) {
      active.jsonReads.set(filePath, new Set([JSON_WHOLE]));
    }
    if (!isLoadedScript(script)) {
      continue;
    }
    active.loaded.add(filePath);
    if (CONTENT_QUERY.test(moduleId)) {
      active.paths.read.add(filePath);
    }
    if (COMMONJS_FILE.test(filePath) || requireCache[filePath] || isExecutedScript(script)) {
      active.executed.add(filePath);
    }
  }
}

function recordJSON(active) {
  const sorted = (set) => Array.from(set).filter((p) => p !== active.testPath).sort();
  const jsonReads = Object.fromEntries([...active.jsonReads].map(([file, reads]) => [file, [...reads]]));
  // The order matters: the reporter looks for hasCoverage near the start of the file.
  return JSON.stringify({
    testPath: active.testPath,
    hasCoverage: active.hasCoverage,
    executedFiles: sorted(active.assumeExecuted ? new Set([...active.executed, ...active.loaded]) : active.executed),
    loadedFiles: sorted(active.loaded),
    fsReads: sorted(active.paths.read),
    fsExists: sorted(active.paths.exists),
    fsModes: sorted(active.paths.mode),
    fsLists: sorted(active.paths.list),
    fsTrees: sorted(active.paths.tree),
    fsLinks: sorted(active.paths.link),
    fsPresent: sorted(active.present),
    envReads: Array.from(active.envKeys).sort(),
    ...(Object.keys(jsonReads).length > 0 ? { jsonReads } : {}),
    ...(active.uncacheableReasons.length > 0 ? { uncacheableReason: active.uncacheableReasons.join('; ') } : {}),
  });
}

function writeRecord(active) {
  if (!coverageDir || !active.testPath) {
    return;
  }
  // One file can run in several projects, each with its own reads. The project name keeps
  // those records apart; a run with no projects hashes the path alone, as before.
  const projectName = globalThis.__vitest_worker__?.ctx?.projectName || '';
  const hash = crypto.createHash('sha256').update(`${projectName}\0${active.testPath}`).digest('hex').slice(0, 24);
  const outPath = path.join(coverageDir, `${hash}.json`);
  const tmpPath = `${outPath}.${process.pid}.tmp`;
  state.origFs.mkdirSync(coverageDir, { recursive: true });
  state.origFs.writeFileSync(tmpPath, recordJSON(active));
  state.origFs.renameSync(tmpPath, outPath);
  active.written = true;
}

// writeLate rewrites the record when something arrives after it was first written: a cleanup
// returned by beforeAll, the code after aroundAll, a timer.
function writeLate() {
  if (state.phase === PHASE_LATE && state.active?.written) {
    writeRecord(state.active);
  }
}

const INSTALLERS = {
  fs: () => installFsHooks(recordPath),
  env: () => installEnvHook(rawEnv, recordEnvKey),
  processes: () => guard.installChildProcessHooks({ refuse: recordUncacheable }),
  threads: () => guard.installWorkerThreadsHooks({ refuse: recordUncacheable }),
  network: () => guard.installNetworkHooks({ network: recordNetworkAccess }),
};

// A hook that cannot be installed means this runtime is not the Node that tc knows. The test
// still has to run: what it reads may go unseen, so its pass is not cached.
function installHooks() {
  for (const [name, install] of Object.entries(INSTALLERS)) {
    if (state.installed.has(name)) continue;
    state.installed.add(name);
    try {
      install();
    } catch (err) {
      const reason = `tc could not hook this runtime (${err?.message || err})`;
      state.failures.push(reason);
      state.active.uncacheableReasons.push(reason);
      reportTcEvent('warn', 'hook_install_failed', 'tc could not hook this runtime; its passing files are not cached', {
        hook: name,
        error: errorText(err),
        node: process.version,
      });
    }
  }
}

async function startCoverage() {
  if (!coverageDir || rawEnv.TESTCACHE_DISABLE_V8_COVERAGE === '1') {
    return false;
  }
  try {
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
      await state.session.post('Profiler.startPreciseCoverage', { callCount: false, detailed: false });
      state.coverageStarted = true;
    } else {
      await state.session.post('Profiler.takePreciseCoverage');
    }
    return true;
  } catch (err) {
    reportTcEvent('warn', 'coverage_unavailable', 'V8 coverage could not start; tc keys these files on their static imports', {
      error: errorText(err),
    });
    try {
      state.session?.disconnect();
    } catch {}
    state.session = null;
    state.profilerEnabled = false;
    state.coverageStarted = false;
    return false;
  }
}

// Code that runs before the setup file can only be observed by the preload.
function refusalWithoutPreload() {
  const config = globalThis.__vitest_worker__?.config;
  if (state.preloaded || !config) return '';
  if (config.sequence?.setupFiles === 'parallel') {
    return 'sequence.setupFiles is parallel and tc could not load its hooks before the setup files';
  }
  const environment = String(config.environment || '');
  if (environment.includes('/') || environment.startsWith('.')) {
    return 'a custom environment file runs before tc could load its hooks';
  }
  return '';
}

// onTestFileEnd calls done after the last hook and cleanup of the test file, through Vitest 3's
// own runner. A runner of the project's may run more code of its own later: it gets no call.
async function onTestFileEnd(done) {
  const configEntry = rawEnv.TESTCACHE_VITEST_CONFIG_ENTRY;
  if (!configEntry || globalThis.__vitest_worker__?.config?.runner) return;
  try {
    const runners = await import(pathToFileURL(path.join(path.dirname(configEntry), 'runners.js')).href);
    const proto = runners.VitestTestRunner?.prototype;
    const original = proto?.onAfterRunSuite;
    if (typeof original !== 'function') return;
    proto.onAfterRunSuite = async function onAfterRunSuite(suite, ...rest) {
      await original.call(this, suite, ...rest);
      if (suite && 'filepath' in suite) await done();
    };
  } catch (err) {
    reportTcEvent('info', 'runner_unobserved', 'the end of a test file could not be observed; every module it loads counts as executed', {
      error: errorText(err),
    });
  }
}

module.exports = async function install({ afterAll, aroundAll, beforeAll, beforeEach, expect }) {
  if (!(state.phase === PHASE_PRELOAD && state.active)) {
    state.active = newRecord();
  }
  const active = state.active;
  state.phase = PHASE_TEST;
  installHooks();
  recordUncacheable(refusalWithoutPreload());
  hookSnapshotEnvironment(globalThis.__vitest_worker__?.config?.snapshotOptions?.snapshotEnvironment);
  beforeEach(() => {
    const snapEnv =
      expect.getState()?.snapshotState?.environment ||
      globalThis.__vitest_worker__?.config?.snapshotOptions?.snapshotEnvironment;
    hookSnapshotEnvironment(snapEnv);
  }, HOOK_TIMEOUT_MS);

  const covStarted = await startCoverage();

  const takeCoverage = async () => {
    if (!covStarted || !state.session) return;
    try {
      const taken = await state.session.post('Profiler.takePreciseCoverage');
      addCoverage(active, taken?.result || []);
      active.hasCoverage = true;
    } catch (err) {
      active.hasCoverage = false;
      reportTcEvent('warn', 'coverage_unavailable', 'V8 coverage could not be read; tc keys these files on their static imports', {
        error: errorText(err),
      });
    }
  };
  // Without aroundAll (Vitest 3) no hook runs after the cleanups of the test file when they
  // are not in stack order, which Vitest before 3.2 does not keep for them either. Until the
  // runner says that the file ended, every module it loaded counts as executed.
  const sequence = globalThis.__vitest_worker__?.config?.sequence?.hooks;
  const minor = Number.parseInt((rawEnv.TESTCACHE_VITEST_VERSION || '').split('.')[1], 10);
  const inOrder = (vitestMajor > 3 || minor >= 2) && (!sequence || sequence === 'stack');
  active.assumeExecuted = typeof aroundAll !== 'function' && !inOrder;

  let flushing = Promise.resolve();
  const flush = () => {
    flushing = flushing.then(async () => {
      const snapState = expect.getState()?.snapshotState;
      if (snapState?.snapshotPath && state.phase === PHASE_TEST) {
        // Plain, not raw: tc always lists the default snapshot file that way.
        recordPath('exists', snapState.snapshotPath);
      }
      state.phase = PHASE_LATE;
      const rawTestPath = active.testPath || expect.getState()?.testPath || globalThis.__vitest_worker__?.filepath;
      if (!coverageDir || !rawTestPath) return;
      active.testPath = active.testPath || realpathSafe(rawTestPath);
      await takeCoverage();
      writeRecord(active);
    });
    return flushing;
  };

  // The hooks of a test file end with its afterAll, the cleanups its beforeAll returned and
  // the code after aroundAll. tc takes a record after each, whichever turns out to be last.
  aroundAll?.(async (runSuite) => {
    await runSuite();
    await flush();
  }, HOOK_TIMEOUT_MS);
  if (active.assumeExecuted) {
    await onTestFileEnd(async () => {
      active.assumeExecuted = false;
      await flush();
    });
  }
  beforeAll(() => flush, HOOK_TIMEOUT_MS);
  afterAll(flush, HOOK_TIMEOUT_MS);
};

// preload installs the hooks before Vitest runs anything of the project: a custom
// environment, or setup files running in parallel with tc's own.
module.exports.preload = function preload() {
  if (!coverageDir) return;
  state.preloaded = true;
  state.phase = PHASE_PRELOAD;
  state.active = newRecord();
  installHooks();
};
