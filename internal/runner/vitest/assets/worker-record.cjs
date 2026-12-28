// Adds what a test file read, and why it cannot be cached, to the record being taken.
const path = require('node:path');
const common = require('./hooks-common.cjs');
const adapter = require('./vitest-worker.cjs');
const state_ = require('./worker-state.cjs');
const { writeLate } = require('./worker-write.cjs');

const { existedBeforeRun, toPathString, callSites, callerFiles, isProjectCodeFile, NODE_MODULES } = common;
const { PHASE_PRELOAD, PHASE_TEST, state, rawEnv, repoRoot, runtimeDir, resolveWithMissingAncestor, within } = state_;

const STACK_DEPTH = 30;

// Vitest 3 loads modules in the worker through vite-node, which checks with existsSync that
// each imported file exists. That is module loading, tracked through coverage, not a read by
// the test: without this, every imported module would count as read, executed or not.
// Vitest 4 and later load modules another way, so only Vitest 3 pays for the check.
const viteNodeLoadsModules = adapter.loadsThroughViteNode(adapter.parseVersion(rawEnv.TESTCACHE_VITEST_VERSION));

function calledFromViteNode() {
  if (!viteNodeLoadsModules) {
    return false;
  }
  for (const site of callSites(10)) {
    const file = site.getFileName() || '';
    if (file && !file.includes(__dirname + path.sep)) {
      return adapter.isViteNodeFile(file);
    }
  }
  return false;
}

function isExcludedPath(rp) {
  return !within(repoRoot, rp) || `${rp}${path.sep}`.includes(NODE_MODULES) || (runtimeDir !== '' && within(runtimeDir, rp));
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

module.exports = { recordPath, recordEnvKey, recordUncacheable, recordNetworkAccess };
