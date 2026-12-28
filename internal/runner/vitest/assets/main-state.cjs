// The state of the main-process hooks. Vitest loads them once per project: one state for the
// process.
const { AsyncLocalStorage } = require('node:async_hooks');
const fs = require('node:fs');
const path = require('node:path');

const STATE_KEY = Symbol.for('testcache.mainHooks');

const state = (globalThis[STATE_KEY] ||= {
  context: new AsyncLocalStorage(),
  modules: new Map(),
  files: new Set(),
  present: new Set(),
  refusals: new Set(),
  written: new Set(),
  installed: false,
  configLoaded: false,
  resolvingProjects: false,
  repoRoot: '',
  runtimeDir: '',
});

function realpathOr(p) {
  try {
    return fs.realpathSync(p);
  } catch {
    return p;
  }
}

const within = (dir, p) => p === dir || p.startsWith(dir + path.sep);

module.exports = { state, realpathOr, within };
