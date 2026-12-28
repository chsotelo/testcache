// Records which environment variables code reads.
const { createRequire, syncBuiltinESMExports } = require('node:module');
const path = require('node:path');
const { isProxy } = require('node:util/types');
const { toPathString, mirrorFunction, hookFunction } = require('./hooks-common.cjs');

const fs = createRequire(__filename)('node:fs');
const readFileSync = fs.readFileSync.bind(fs);
const ownDirMarker = __dirname + path.sep;
const SELF_NAME = 'hooks-env.cjs';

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
    return file && !file.includes(ownDirMarker) && !file.endsWith(SELF_NAME);
  });
  const file = toPathString(caller?.getFileName() || '');
  if (!file || !file.endsWith(path.sep + debugEntrySuffix)) {
    return false;
  }
  let verdict = debugListings.get(file);
  if (verdict === undefined) {
    try {
      const source = readFileSync(file, 'utf8');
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

// installEnvHook replaces process.env with a proxy and calls record(key) for every read and
// listing (with a tc: pseudo key) of the environment.
function installEnvHook(rawEnv, record) {
  const recordEnvKey = (prop) => {
    if (typeof prop !== 'string') {
      return;
    }
    if (prop.startsWith('TESTCACHE_') || TC_OWN_ENV_KEYS.has(prop) || IGNORED_ENV_KEYS.has(prop)) {
      return;
    }
    record(prop);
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
      record(listedByDebugPackage() ? DEBUG_ENV_NAMES_KEY : ENV_NAMES_KEY);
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
  installListingHooks(envProxy, recordEnvKey, () => {
    listing = null;
  });
  installStructuredClone(rawEnv, envProxy, recordEnvKey, record);
  installHomedir(recordEnvKey);
  syncBuiltinESMExports();
}

// To the proxy these calls look like Object.keys, which reveals names only. But the first one
// hands out every value, and after the other two the caller asks for the descriptors itself.
function installListingHooks(envProxy, recordEnvKey, closeListing) {
  const after = (holder, name, seen) => {
    const orig = holder[name];
    holder[name] = mirrorFunction(
      function tcListingHook(target) {
        const out = orig(target);
        if (target === envProxy) seen(out);
        return out;
      },
      orig,
      () => {},
    );
  };
  after(Object, 'getOwnPropertyDescriptors', (descriptors) => Object.keys(descriptors).forEach((key) => recordEnvKey(key)));
  after(Object, 'getOwnPropertyNames', closeListing);
  after(Reflect, 'ownKeys', closeListing);
}

// structuredClone refuses a proxy, so cloning process.env, which Node allows, has to clone a
// copy of it. Only the plain objects and arrays around it are rebuilt: any other proxy still
// throws, as it does without tc.
function installStructuredClone(rawEnv, envProxy, recordEnvKey, record) {
  const origClone = globalThis.structuredClone;
  if (typeof origClone !== 'function') return;
  const plain = (value, depth) => {
    if (value === envProxy) {
      record(ENV_NAMES_KEY);
      for (const key of Object.keys(rawEnv)) recordEnvKey(key);
      return { ...rawEnv };
    }
    if (depth > 8 || value === null || typeof value !== 'object' || isProxy(value)) return value;
    const isArray = Array.isArray(value);
    if (!isArray && Object.getPrototypeOf(value) !== Object.prototype) return value;
    const copy = Object.fromEntries(Object.entries(value).map(([key, item]) => [key, plain(item, depth + 1)]));
    // An array may hold named properties too, and structuredClone clones or refuses them.
    return isArray ? Object.assign(new Array(value.length), copy) : copy;
  };
  globalThis.structuredClone = mirrorFunction(
    function tcStructuredClone(value, ...rest) {
      try {
        return origClone(value, ...rest);
      } catch (err) {
        if (err?.name !== 'DataCloneError') throw err;
        return origClone(plain(value, 0), ...rest);
      }
    },
    origClone,
    () => {},
  );
}

// os.homedir answers from the environment without reading process.env.
function installHomedir(recordEnvKey) {
  hookFunction(createRequire(__filename)('node:os'), 'homedir', () => {
    recordEnvKey('HOME');
    recordEnvKey('USERPROFILE');
  });
}


module.exports = { installEnvHook };
