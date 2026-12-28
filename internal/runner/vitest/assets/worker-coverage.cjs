// Takes the V8 coverage of a test file and sorts its scripts into what was loaded and run.
const { createRequire } = require('node:module');
const path = require('node:path');
const { fileURLToPath } = require('node:url');
const { toPathString, stripQueryAndHash } = require('./hooks-common.cjs');
const { state, rawEnv, coverageDir, reportTcEvent, errorText } = require('./worker-state.cjs');

const JSON_WHOLE = '*';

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
  p = stripQueryAndHash(p);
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

async function takeCoverage(active) {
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
}

module.exports = { startCoverage, takeCoverage };
