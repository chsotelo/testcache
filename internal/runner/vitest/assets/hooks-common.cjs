// Helpers shared by the hooks of the workers and of the Vite main process.
const path = require('node:path');
const { fileURLToPath } = require('node:url');
const { promisify } = require('node:util');
const adapter = require('./vitest-worker.cjs');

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


// The path of a module id, without its query and hash.
function stripQueryAndHash(raw) {
  const id = raw || '';
  const at = id.search(/[?#]/);
  return at === -1 ? id : id.slice(0, at);
}

// resolveWithMissingAncestor is where absPath leads when its last parts do not exist: the
// symlinks of the nearest directory that does are still followed.
function resolveWithMissingAncestor(absPath, realpath) {
  const tail = [];
  let cur = absPath;
  for (;;) {
    try {
      return path.join(realpath(cur), ...tail);
    } catch {
      const parent = path.dirname(cur);
      if (parent === cur) return absPath;
      tail.unshift(path.basename(cur));
      cur = parent;
    }
  }
}

// callSites reads the raw call sites, a few frames deep. Asking for `.stack` as text made
// Vitest format the whole trace through its source maps on every first read of a path, which
// cost more than everything else these hooks do.
function callSites(depth) {
  const prepare = Error.prepareStackTrace;
  const limit = Error.stackTraceLimit;
  let sites;
  try {
    Error.prepareStackTrace = (_err, frames) => frames;
    Error.stackTraceLimit = depth;
    sites = new Error().stack;
  } finally {
    Error.prepareStackTrace = prepare;
    Error.stackTraceLimit = limit;
  }
  return Array.isArray(sites) ? sites : [];
}

// tc's own files all sit in one directory: a frame there is never the caller that matters.
const OWN_DIR = __dirname + path.sep;

// Stands for a module Vite's runner evaluated from a string, whose frames carry no file name.
// The runner inlines project code; installed packages are loaded by Node under their path.
const INLINED_MODULE = path.join(path.sep, 'tc-inlined-module');

// callerFiles returns the files on the stack, nearest first, without Node's and tc's own.
function callerFiles(depth) {
  const out = [];
  for (const site of callSites(depth)) {
    // Code a module runner evaluates has no file name, only the source URL it declares.
    let file = site.getFileName() || site.getScriptNameOrSourceURL?.() || '';
    if (!file && site.isEval?.() && adapter.MODULE_RUNNER.test(site.getEvalOrigin?.() || '')) file = INLINED_MODULE;
    if (file.startsWith('file://')) file = toPathString(file) || '';
    if (!file || file.startsWith('node:') || file.startsWith(OWN_DIR) || !path.isAbsolute(file)) continue;
    out.push(file);
  }
  return out;
}

const NODE_MODULES = `${path.sep}node_modules${path.sep}`;

// isProjectCodeFile reports whether a stack frame belongs to the project and not to an
// installed package.
function isProjectCodeFile(file) {
  return !file.includes(NODE_MODULES) || adapter.isBundledConfig(file);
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


function hookFunction(holder, name, record) {
  const orig = holder?.[name];
  if (typeof orig !== 'function') return;
  holder[name] = mirrorFunction(
    function tcHook(...args) {
      record(args);
      return orig.apply(this, args);
    },
    orig,
    record,
  );
}

// Taken before any hook replaces it.
const { statSync } = require('node:fs');
const RUN_START_MS = Number(process.env.TESTCACHE_RUN_START_MS) || 0;

// existedBeforeRun tells an input that is there while the run reads it from a file the run
// itself made: only the first one, gone when the run ends, means that the tree was changed
// under it.
function existedBeforeRun(file) {
  try {
    const info = statSync(file, { throwIfNoEntry: false });
    return Boolean(info) && Math.min(info.birthtimeMs || info.ctimeMs, info.ctimeMs) < RUN_START_MS;
  } catch {
    return false;
  }
}

module.exports = { stripQueryAndHash, resolveWithMissingAncestor, existedBeforeRun, toPathString, callSites, callerFiles, isProjectCodeFile, mirrorFunction, hookFunction, NODE_MODULES };
