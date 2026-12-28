// What loading the project config reads from the environment, including what it takes from
// Vite's loadEnv.
import fs from 'node:fs';
import nodeModule from 'node:module';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { errorText, realpathSafe, reportTcEvent } from './main-util.mjs';
import { readByViteResolvingAConfig, vitePackageDir } from './vitest-main.mjs';

const ENV_USE_KEY = 'testcache.envUse';
// Set by tc's own integrations to label the run log; never an input of the project config.
const TC_LABEL_ENV = 'TC_INVOKED_BY';
const FILE_URL_PREFIX = 'file:';
const DATA_URL_PREFIX = 'data:';
const OWN_URL = new URL('.', import.meta.url).href;

// What the project config read from the environment, shared with the loadEnv stand-in below.
// `quiet` is above zero while Vite's own loadEnv runs: it copies the whole environment, and
// what counts is what the config then takes from its result.
// One state for the whole process: Vitest 5 loads this file again for every project that
// extends the root config, several at once.
const envUse = globalThis[Symbol.for(ENV_USE_KEY)] || {
  keys: new Set(),
  quiet: 0,
  trackLoadEnv: null,
  loads: 0,
  rawEnv: null,
};

globalThis[Symbol.for(ENV_USE_KEY)] = envUse;

export function recordEnvKey(key) {
  if (typeof key === 'string' && !key.startsWith('TESTCACHE_') && key !== TC_LABEL_ENV) envUse.keys.add(key);
}

export const usedEnvKeys = () => Array.from(envUse.keys).sort();

// Runs fn with process.env wrapped so every key it reads by name is recorded. Loads that
// overlap share one proxy, removed when the last of them ends: each installing and removing
// its own left a stale proxy behind, or took away the one another load still needed.
export async function recordEnvReads(fn) {
  const noteKey = (key) => {
    if (envUse.quiet === 0 && !readByViteResolvingAConfig(OWN_URL)) recordEnvKey(key);
  };
  const setEnv = (value) =>
    Object.defineProperty(process, 'env', { value, configurable: true, writable: true, enumerable: true });
  if (envUse.loads === 0) {
    envUse.rawEnv = process.env;
    setEnv(
      new Proxy(envUse.rawEnv, {
        get(target, key) {
          noteKey(key);
          return Reflect.get(target, key, target);
        },
        has(target, key) {
          noteKey(key);
          return Reflect.has(target, key);
        },
        // Without this trap, assigning a key that exists (`process.env.X ||= 'a'` when X is
        // empty) redefines it through the proxy with a bare value descriptor, which
        // process.env rejects: "'process.env' only accepts a configurable, writable, and
        // enumerable data descriptor".
        set(target, key, value) {
          return Reflect.set(target, key, value);
        },
      }),
    );
  }
  envUse.loads++;
  try {
    return await fn();
  } finally {
    envUse.loads--;
    if (envUse.loads === 0) setEnv(envUse.rawEnv);
  }
}

// Vite expands `$VAR` in .env files against the whole environment, so a value loadEnv returns
// may depend on a variable the config never names. True when that cannot be ruled out.
function envFilesMayExpand(mode, envDir) {
  if (envDir === false) return false;
  if (typeof envDir !== 'string' || typeof mode !== 'string') return true;
  for (const name of ['.env', '.env.local', `.env.${mode}`, `.env.${mode}.local`]) {
    try {
      if (fs.readFileSync(path.join(envDir, name), 'utf8').includes('$')) return true;
    } catch (err) {
      if (err?.code !== 'ENOENT' && err?.code !== 'ENOTDIR' && err?.code !== 'EISDIR') return true;
    }
  }
  return false;
}

// loadEnv reads every environment variable, whatever the prefix, so recording its reads makes
// the whole environment (session ids, shell counters, ...) an input of every test. Instead the
// result is handed back with one accessor per key: a key is recorded when the config, or a
// plugin later in the run, actually reads it. Copying the object whole (`{ ...env }`,
// `test.env`) reads every key and records them all. The result stays a plain object, so it
// can still be cloned to the workers.
function trackLoadEnv(realLoadEnv, args) {
  if (envFilesMayExpand(args[0], args[1])) return realLoadEnv(...args);
  envUse.quiet++;
  let loaded;
  try {
    loaded = realLoadEnv(...args);
  } finally {
    envUse.quiet--;
  }
  if (!loaded || typeof loaded !== 'object') return loaded;
  const tracked = {};
  for (const key of Object.keys(loaded)) {
    let value = loaded[key];
    Object.defineProperty(tracked, key, {
      enumerable: true,
      configurable: true,
      get() {
        recordEnvKey(key);
        return value;
      },
      set(next) {
        value = next;
      },
    });
  }
  return tracked;
}
envUse.trackLoadEnv = trackLoadEnv;
envUse.trackLoadEnv = trackLoadEnv;

function buildViteStandIn(realViteURL, hasDefault) {
  const real = JSON.stringify(realViteURL);
  const source = [
    `export * from ${real};`,
    hasDefault ? `export { default } from ${real};` : '',
    `import { loadEnv as realLoadEnv } from ${real};`,
    `const use = globalThis[Symbol.for(${JSON.stringify(ENV_USE_KEY)})];`,
    'export function loadEnv(...args) {',
    '  return use && use.trackLoadEnv ? use.trackLoadEnv(realLoadEnv, args) : realLoadEnv(...args);',
    '}',
  ].join('\n');
  return `${DATA_URL_PREFIX}text/javascript,${encodeURIComponent(source)}`;
}

// While the project config loads, its `import ... from 'vite'` resolves to a stand-in that
// re-exports Vite and wraps loadEnv. Returns a function that removes the redirection; on a
// Node without module.registerHooks, or any surprise, nothing is redirected and every read
// of loadEnv is recorded as before.
export function redirectConfigViteImport(viteEntry, hasDefault) {
  const noop = () => {};
  if (typeof nodeModule.registerHooks !== 'function' || !viteEntry.startsWith(FILE_URL_PREFIX)) return noop;
  try {
    const realVitePath = realpathSafe(fileURLToPath(viteEntry));
    const realViteURL = pathToFileURL(realVitePath).href;
    const vitePackageURL = pathToFileURL(vitePackageDir(realVitePath)).href + '/';
    const standInURL = buildViteStandIn(realViteURL, hasDefault);
    const hooks = nodeModule.registerHooks({
      resolve(specifier, context, nextResolve) {
        const resolved = nextResolve(specifier, context);
        const parent = context?.parentURL || '';
        const fromImport = Array.isArray(context?.conditions) && context.conditions.includes('import');
        if (
          resolved?.url === realViteURL &&
          fromImport &&
          parent.startsWith(FILE_URL_PREFIX) &&
          !parent.startsWith(vitePackageURL)
        ) {
          return { ...resolved, url: standInURL, format: 'module', shortCircuit: true };
        }
        return resolved;
      },
    });
    return () => hooks.deregister();
  } catch (err) {
    reportTcEvent('js.config', 'info', 'loader_hooks_unavailable', "the config's vite import could not be redirected; every loadEnv read is recorded", {
      error: errorText(err),
    });
    return noop;
  }
}
