// What the worker hooks share: one state per worker, the paths of the run and the run log.
const { createRequire } = require('node:module');
const path = require('node:path');
const common = require('./hooks-common.cjs');

const HOOK_KEY = Symbol.for('testcache.workerHooks');

// The phases of a test file's worker. Outside `test`, Vitest's own code reads files and
// variables too, so a read counts only when project code is on the stack.
const PHASE_PRELOAD = 'preload';

const PHASE_TEST = 'test';

const PHASE_LATE = 'late';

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
      unlinkSync: fs.unlinkSync.bind(fs),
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
  return common.resolveWithMissingAncestor(absPath, (p) => {
    let real = state.realpathCache.get(p);
    if (real === undefined) {
      real = state.origFs.realpathSync(p);
      state.realpathCache.set(p, real);
    }
    return real;
  });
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

module.exports = {
  PHASE_PRELOAD,
  PHASE_TEST,
  PHASE_LATE,
  state,
  rawEnv,
  coverageDir,
  repoRoot,
  runtimeDir,
  realpathSafe,
  resolveWithMissingAncestor,
  newRecord,
  within,
  reportTcEvent,
  errorText,
};
