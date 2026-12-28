// Everything tc's CommonJS hooks rely on that is internal to Vitest or Vite: the workers, and
// the main-process hooks. Each function finds the shape it knows or names the capability that
// is missing. docs/development.md lists them.
const path = require('node:path');
const { pathToFileURL } = require('node:url');

const missingCapability = (name) => `tc cannot read Vitest internals it needs (capability: ${name})`;

// ---- worker state ----

const workerState = () => globalThis.__vitest_worker__;
const workerConfig = () => workerState()?.config;
const projectName = () => workerState()?.ctx?.projectName || '';
const workerTestFile = () => workerState()?.filepath;
// The environment of this file, docblock included. Vitest 3 leaves it out of the config.
const workerEnvironment = () => workerState()?.environment?.name || workerState()?.ctx?.environment?.name || workerConfig()?.environment;

// The records of one file in two projects are told apart by the name in the worker's state.
const checkWorkerState = () => (workerState()?.ctx && workerConfig() ? '' : missingCapability('worker-state'));

// ---- code that runs before the setup file ----

const isFileName = (name) => typeof name === 'string' && /[\\/]/.test(name);

// codeBeforeSetup says why code of the project runs in a worker before tc's setup file, or
// beside it, and '' when none does. The main process preloads the hooks for such a config; a
// worker that could not load them there refuses to cache.
function codeBeforeSetup(config, environment = config.environment) {
  if (config.sequence?.setupFiles === 'parallel') {
    return 'sequence.setupFiles is parallel and tc could not load its hooks before the setup files';
  }
  const named = {
    environment:
      String(environment || '').startsWith('.') ||
      isFileName(environment) ||
      (config.environmentMatchGlobs || []).some(([, name]) => isFileName(name)),
    runner: isFileName(config.runner),
    'snapshot environment': isFileName(config.snapshotEnvironment || config.snapshotOptions?.snapshotEnvironment),
  };
  const what = Object.keys(named).find((key) => named[key]);
  return what ? `a custom ${what} file runs before tc could load its hooks` : '';
}

// ---- versions and module loading ----

function parseVersion(text) {
  const [major, minor] = String(text || '').split('.').map((part) => Number.parseInt(part, 10));
  return { major, minor };
}

// Vitest 3 loads modules in the worker through vite-node; later majors do not.
const loadsThroughViteNode = ({ major }) => Number.isNaN(major) || major < 4;

const VITE_NODE_DIR = `${path.sep}node_modules${path.sep}vite-node${path.sep}`;
const isViteNodeFile = (file) => file.includes(VITE_NODE_DIR);

// Stack frames of code a module runner evaluates from a string.
const MODULE_RUNNER = /\brunInlinedModule\b|[\\/]vite-node[\\/]/;

// Vite runs a config from a bundled copy beside it or under node_modules/.vite-temp.
const isTimestampedConfig = (file) => file.includes('.timestamp-');
const isBundledConfig = (file) => file.includes(`${path.sep}.vite-temp${path.sep}`) || isTimestampedConfig(file);

// Vite's own plugins, by name.
const isViteOwnPlugin = (name) => name.startsWith('vite:') || name.startsWith('builtin:') || name === 'alias';
// Vite's plugins list directories to resolve and to glob, which tc follows on its own.
const LISTING_PLUGINS = new Set(['vite:css', 'vite:css-post', 'vite:dynamic-import-vars']);
const isListingPlugin = (name) => LISTING_PLUGINS.has(name);

// ---- hooks ----

// Cleanups of a test file run in reverse order of registration from Vitest 3.2, unless the
// config asks for another order.
function cleansUpInOrder({ major, minor }) {
  const order = workerConfig()?.sequence?.hooks;
  return (major > 3 || minor >= 2) && (!order || order === 'stack');
}

// ---- snapshots ----

const snapshotEnvironment = (expect) =>
  expect?.getState()?.snapshotState?.environment || workerConfig()?.snapshotOptions?.snapshotEnvironment;

// Snapshot files are read through this object, not always through fs.
function hookSnapshotEnvironment(snapEnv, record) {
  if (!snapEnv || snapEnv.__tcHooked) return '';
  const origRead = snapEnv.readSnapshotFile;
  const origResolve = snapEnv.resolveRawPath;
  if (typeof origRead === 'function') {
    snapEnv.readSnapshotFile = function tcReadSnapshotFile(filepath, ...rest) {
      record(filepath);
      return origRead.call(this, filepath, ...rest);
    };
  }
  if (typeof origResolve === 'function') {
    snapEnv.resolveRawPath = async function tcResolveRawPath(testPath, rawPath, ...rest) {
      const resolved = await origResolve.call(this, testPath, rawPath, ...rest);
      record(resolved);
      return resolved;
    };
  }
  snapEnv.__tcHooked = true;
  return typeof origRead === 'function' && typeof origResolve === 'function'
    ? ''
    : missingCapability('snapshot-environment');
}

// ---- runner ----

// patchFileEnd calls done after the last hook and cleanup of a test file, through Vitest's own
// runner. A runner of the project's may run more code of its own later: it gets no call.
async function patchFileEnd(configEntry, done) {
  if (!configEntry || workerConfig()?.runner) return '';
  const runners = await import(pathToFileURL(path.join(path.dirname(configEntry), 'runners.js')).href);
  const proto = runners.VitestTestRunner?.prototype;
  const original = proto?.onAfterRunSuite;
  if (typeof original !== 'function') return missingCapability('runner-file-end');
  proto.onAfterRunSuite = async function onAfterRunSuite(suite, ...rest) {
    await original.call(this, suite, ...rest);
    if (suite && 'filepath' in suite) await done();
  };
  return '';
}

module.exports = {
  missingCapability,
  workerConfig,
  projectName,
  workerTestFile,
  workerEnvironment,
  checkWorkerState,
  codeBeforeSetup,
  parseVersion,
  loadsThroughViteNode,
  isViteNodeFile,
  MODULE_RUNNER,
  isTimestampedConfig,
  isBundledConfig,
  isViteOwnPlugin,
  isListingPlugin,
  cleansUpInOrder,
  snapshotEnvironment,
  hookSnapshotEnvironment,
  patchFileEnd,
};
