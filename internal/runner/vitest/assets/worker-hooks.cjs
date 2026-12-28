// The hooks a Vitest worker runs under tc. They record what each test file executed and
// read, and write one record per (project, file) into TESTCACHE_COVERAGE_DIR. tc-preload.cjs
// installs them before anything of the project runs; the setup file then connects them to
// Vitest's own hooks.
const { installFsHooks } = require('./hooks-fs.cjs');
const guard = require('./hooks-guard.cjs');
const { installEnvHook } = require('./hooks-env.cjs');
const adapter = require('./vitest-worker.cjs');
const { PHASE_PRELOAD, PHASE_TEST, PHASE_LATE, state, rawEnv, coverageDir, realpathSafe, newRecord, reportTcEvent, errorText } = require('./worker-state.cjs');
const { writeRecord } = require('./worker-write.cjs');
const { recordPath, recordEnvKey, recordUncacheable, recordNetworkAccess } = require('./worker-record.cjs');
const { startCoverage, takeCoverage } = require('./worker-coverage.cjs');
require('./worker-json.cjs');

// tc's hooks must not fail a test run whose hookTimeout is short.
const HOOK_TIMEOUT_MS = 600000;
const vitestVersion = adapter.parseVersion(rawEnv.TESTCACHE_VITEST_VERSION);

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

// Code that runs before the setup file can only be observed by the preload.
function refusalWithoutPreload() {
  const config = adapter.workerConfig();
  if (state.preloaded || !config) return '';
  return adapter.codeBeforeSetup(config, adapter.workerEnvironment());
}

function hookSnapshots(snapEnv) {
  recordUncacheable(adapter.hookSnapshotEnvironment(snapEnv, (file) => recordPath('read', file)));
}

// Without the end of the file every module it loads counts as executed, which is the safe side.
async function onTestFileEnd(done) {
  const unobserved = (error) =>
    reportTcEvent('info', 'runner_unobserved', 'the end of a test file could not be observed; every module it loads counts as executed', {
      error,
    });
  try {
    const missing = await adapter.patchFileEnd(rawEnv.TESTCACHE_VITEST_CONFIG_ENTRY, done);
    if (missing) unobserved(missing);
  } catch (err) {
    unobserved(errorText(err));
  }
}

module.exports = async function install({ afterAll, aroundAll, beforeAll, beforeEach, expect }) {
  if (!(state.phase === PHASE_PRELOAD && state.active)) {
    state.active = newRecord();
  }
  const active = state.active;
  state.phase = PHASE_TEST;
  installHooks();
  recordUncacheable(adapter.checkWorkerState());
  recordUncacheable(refusalWithoutPreload());
  hookSnapshots(adapter.workerConfig()?.snapshotOptions?.snapshotEnvironment);
  beforeEach(() => hookSnapshots(adapter.snapshotEnvironment(expect)), HOOK_TIMEOUT_MS);

  const covStarted = await startCoverage();

  // Without aroundAll (Vitest 3) no hook runs after the cleanups of the test file when they
  // are not in stack order, which Vitest before 3.2 does not keep for them either. Until the
  // runner says that the file ended, every module it loaded counts as executed.
  const inOrder = adapter.cleansUpInOrder(vitestVersion);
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
      const rawTestPath = active.testPath || expect.getState()?.testPath || adapter.workerTestFile();
      if (!coverageDir || !rawTestPath) return;
      active.testPath = active.testPath || realpathSafe(rawTestPath);
      if (covStarted && state.session) await takeCoverage(active);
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
