import fs from 'node:fs';
import nodeModule, { createRequire } from 'node:module';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import vm from 'node:vm';

const CONFIG_LOAD_KEY = Symbol.for('testcache.configLoad');
const ENV_USE_KEY = 'testcache.envUse';
// Set by tc's own integrations to label the run log; never an input of the project config.
const TC_LABEL_ENV = 'TC_INVOKED_BY';
const FILE_URL_PREFIX = 'file:';
const DATA_URL_PREFIX = 'data:';
const PARENT_POLL_MS = 250;

const projectRoot = process.env.TESTCACHE_PROJECT_ROOT || process.cwd();

// Reports a problem to tc's run log: one JSON line in the file tc reads when Vitest exits.
function reportTcEvent(level, code, msg, attrs) {
  const file = process.env.TESTCACHE_EVENTS_FILE;
  if (!file) return;
  try {
    fs.appendFileSync(file, `${JSON.stringify({ level, component: 'js.config', code, msg, attrs })}\n`);
  } catch {
    // The run log is best effort: the run never fails because of it.
  }
}

function errorText(err) {
  return String(err?.message || err);
}
const vitestConfigPath = process.env.TESTCACHE_VITEST_CONFIG_ENTRY;
const vitestConfigEntry = vitestConfigPath ? pathToFileURL(vitestConfigPath).href : 'vitest/config';

let viteEntry = process.env.TESTCACHE_VITE_ENTRY
  ? pathToFileURL(process.env.TESTCACHE_VITE_ENTRY).href
  : '';
if (!viteEntry) {
  try {
    const req = createRequire(vitestConfigPath || `${projectRoot}/package.json`);
    viteEntry = pathToFileURL(req.resolve('vite')).href;
  } catch (err) {
    viteEntry = 'vite';
    reportTcEvent('info', 'vite_unresolved', 'vite could not be resolved from the project; importing it by name', {
      from: vitestConfigPath || projectRoot,
      error: errorText(err),
    });
  }
}

const viteMod = await import(/* @vite-ignore */ viteEntry);
const { loadConfigFromFile } = viteMod;
const { defineConfig } = await import(/* @vite-ignore */ vitestConfigEntry);

const ownDir = path.dirname(fileURLToPath(import.meta.url));
const ownRequire = createRequire(import.meta.url);
const { createAnalysisPlugins } = await import(/* @vite-ignore */ pathToFileURL(path.join(ownDir, 'analysis.mjs')).href);
// Only the run observes the main process: discovery reads the same config.
const mainHooks = process.env.TESTCACHE_REPORT_FILE ? ownRequire(path.join(ownDir, 'main-hooks.cjs')) : null;
mainHooks?.install({
  repoRoot: process.env.TESTCACHE_REPO_ROOT || projectRoot,
  runtimeDir: process.env.TESTCACHE_RUNTIME_DIR,
});
globalThis[Symbol.for('testcache.mainCollect')] = (vitest) => mainHooks?.collect(vitest);

function realpathSafe(p) {
  try {
    return fs.realpathSync(p);
  } catch {
    return path.resolve(p);
  }
}

// Serves the JSON files of trackJson through worker-hooks.cjs, which notes the keys a test
// reads. Only the module Vite itself makes from the file is replaced: if evaluating it does
// not give back the JSON on disk, another plugin changed it, and the file stays a plain
// dependency. Running it here is safe for the same reason it is in a worker: it is the
// project's own build output, and it gets no globals but JSON.
function createTrackJsonPlugin() {
  const tracked = new Set(JSON.parse(process.env.TESTCACHE_TRACK_JSON || '[]'));
  const NAMED_EXPORT = /^export const ([\w$]+) = /gm;
  return {
    name: 'testcache:track-json',
    enforce: 'post',
    transform(code, id) {
      if (!id.endsWith('.json') || !path.isAbsolute(id) || !tracked.has(realpathSafe(id))) {
        return null;
      }
      const file = realpathSafe(id);
      const source = fs.readFileSync(file, 'utf8');
      const names = Array.from(code.matchAll(NAMED_EXPORT), (m) => m[1]);
      const body = code.replace(NAMED_EXPORT, 'const $1 = ').replace(/^export default /m, 'return ');
      let text;
      try {
        text = JSON.stringify(JSON.parse(source.codePointAt(0) === 0xfeff ? source.slice(1) : source));
        if (JSON.stringify(vm.runInNewContext(`(() => {${body}\n})()`, { JSON })) !== text) {
          reportTcEvent('warn', 'track_json_skipped', 'a trackJson file is tracked as a whole file: another plugin changes it', { file });
          return null;
        }
      } catch (err) {
        reportTcEvent('warn', 'track_json_skipped', 'a trackJson file is tracked as a whole file: it could not be read as JSON', {
          file,
          error: errorText(err),
        });
        return null;
      }
      return {
        code: [
          `const raw = JSON.parse(${JSON.stringify(text)});`,
          "const follow = globalThis[Symbol.for('testcache.followJson')];",
          `const json = follow ? follow(${JSON.stringify(file)}, raw) : raw;`,
          ...names.map((name) => `export const ${name} = json[${JSON.stringify(name)}];`),
          'export default json;',
        ].join('\n'),
        map: null,
      };
    },
  };
}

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

function recordEnvKey(key) {
  if (typeof key === 'string' && !key.startsWith('TESTCACHE_') && key !== TC_LABEL_ENV) envUse.keys.add(key);
}

const WRAPPER_NAME = 'wrapper.config.mjs';
const VITE_PACKAGE_SEGMENT = '/node_modules/vite/';

// True when the read comes from Vite resolving a config on its own: resolveConfig calls
// loadEnv, which copies the whole environment to pick the VITE_ variables. Vitest 5 resolves
// its projects at the same time as it loads this file, so those reads pass through the proxy
// below; counting them put every variable of the machine in the key on some runs and not on
// others. Vite does the same after the config is loaded on every version, where it was never
// recorded. A config that calls loadEnv itself is not resolveConfig and is still recorded.
function readByViteResolvingAConfig() {
  const prepare = Error.prepareStackTrace;
  const limit = Error.stackTraceLimit;
  let sites;
  try {
    Error.prepareStackTrace = (_err, callSites) => callSites;
    Error.stackTraceLimit = 10;
    sites = new Error().stack;
  } finally {
    Error.prepareStackTrace = prepare;
    Error.stackTraceLimit = limit;
  }
  if (!Array.isArray(sites)) return false;
  const outside = sites.filter((site) => !(site.getFileName() || '').includes(WRAPPER_NAME));
  const [reader, caller] = outside;
  const inVite = (site) => (site?.getFileName() || '').includes(VITE_PACKAGE_SEGMENT);
  return (
    inVite(reader) && inVite(caller) && reader.getFunctionName() === 'loadEnv' && caller.getFunctionName() === 'resolveConfig'
  );
}

// Runs fn with process.env wrapped so every key it reads by name is recorded. Loads that
// overlap share one proxy, removed when the last of them ends: each installing and removing
// its own left a stale proxy behind, or took away the one another load still needed.
async function recordEnvReads(fn) {
  const noteKey = (key) => {
    if (envUse.quiet === 0 && !readByViteResolvingAConfig()) recordEnvKey(key);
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

function buildViteStandIn(realViteURL) {
  const real = JSON.stringify(realViteURL);
  const source = [
    `export * from ${real};`,
    'default' in viteMod ? `export { default } from ${real};` : '',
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
function redirectConfigViteImport() {
  const noop = () => {};
  if (typeof nodeModule.registerHooks !== 'function' || !viteEntry.startsWith(FILE_URL_PREFIX)) return noop;
  try {
    const realVitePath = realpathSafe(fileURLToPath(viteEntry));
    const realViteURL = pathToFileURL(realVitePath).href;
    // <package>/dist/node/index.js
    const vitePackageURL = pathToFileURL(path.resolve(realVitePath, '..', '..', '..')).href + '/';
    const standInURL = buildViteStandIn(realViteURL);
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
    reportTcEvent('info', 'loader_hooks_unavailable', "the config's vite import could not be redirected; every loadEnv read is recorded", {
      error: errorText(err),
    });
    return noop;
  }
}

// Vitest's main process leads its own process group; if tc dies without stopping it (SIGKILL,
// crash), take the whole group down instead of running on as an orphan.
function exitWhenParentDies() {
  const parentPid = process.ppid;
  const timer = setInterval(() => {
    if (process.ppid === parentPid) return;
    try {
      process.kill(-process.pid, 'SIGKILL');
    } catch {
      process.exit(1);
    }
  }, PARENT_POLL_MS);
  timer.unref();
}

if (process.env.TESTCACHE_REPORT_FILE) {
  exitWhenParentDies();
}

const baseConfigPath = process.env.TESTCACHE_BASE_CONFIG || undefined;
const restoreViteImport = redirectConfigViteImport();
let loaded;
try {
  loaded = await recordEnvReads(() =>
    loadConfigFromFile(
      { command: 'serve', mode: process.env.TESTCACHE_VITE_MODE || 'test' },
      baseConfigPath,
      projectRoot,
    ),
  );
} finally {
  restoreViteImport();
}
mainHooks?.watchEnv(recordEnvKey);
// Read by tc-reporter.mjs when the run ends: what the config load consumed in this (main)
// process, plus the loadEnv keys read after it (inside plugin hooks).
// Vite 7 (Vitest 3) lists them relative to the current directory, Vite 8 as absolute paths.
const configCwd = process.cwd();
globalThis[CONFIG_LOAD_KEY] = {
  dependencies: (loaded?.dependencies || []).map((dep) => path.resolve(configCwd, dep)),
  get envKeys() {
    return Array.from(envUse.keys).sort();
  },
};
const base = loaded ? loaded.config : {};
const baseTest = base.test ? { ...base.test } : {};
const existingPlugins = Array.isArray(base.plugins) ? base.plugins : base.plugins ? [base.plugins] : [];

const existingSetup = Array.isArray(baseTest.setupFiles)
  ? baseTest.setupFiles
  : baseTest.setupFiles
    ? [baseTest.setupFiles]
    : [];

// Vitest can keep transformed modules on disk and reuse them in later runs (on by default
// from Vitest 5, `experimental.fsModuleCache` before). A module served from that cache never
// reaches a plugin's transform hook, which is where tc reads import.meta.glob calls, bare
// imports and factory-less vi.mock calls: the run would pass with those inputs unrecorded.
// It is switched off for the runs tc starts; tc-reporter.mjs refuses to cache if it is
// still on (a CLI flag wins over this file).
function disableModuleCache(testConfig) {
  const major = Number.parseInt(process.env.TESTCACHE_VITEST_VERSION || '', 10);
  if (Number.isNaN(major) || major >= 5) {
    testConfig.fsModuleCache = false;
  }
  if (testConfig.experimental?.fsModuleCache) {
    testConfig.experimental = { ...testConfig.experimental, fsModuleCache: false };
  }
}
disableModuleCache(baseTest);

// `vitest related <sources> --run`: tc passes only the files without a cached pass, and
// Vitest keeps those that import a source. Like the subcommand, finding none is not a failure.
if (process.env.TESTCACHE_RELATED) {
  baseTest.related = JSON.parse(process.env.TESTCACHE_RELATED);
  baseTest.passWithNoTests = true;
}

const setupFile = process.env.TESTCACHE_SETUP_FILE;
if (setupFile) {
  baseTest.setupFiles = [setupFile, ...existingSetup];
}

// tc names the exact files of a run. A path handed to Vitest as a filter would also select
// every file whose path contains it, so the glob result is narrowed instead, on the class
// every project of the run shares.
function restrictToGivenFiles(project) {
  const list = process.env.TESTCACHE_ONLY_FILES;
  const proto = project && Object.getPrototypeOf(project);
  const key = Symbol.for('testcache.onlyFiles');
  if (!list || typeof proto?.globTestFiles !== 'function' || proto[key]) return;
  proto[key] = true;
  const only = new Set(JSON.parse(fs.readFileSync(list, 'utf8')));
  const glob = proto.globTestFiles;
  const keep = (files) => files.filter((file) => only.has(realpathSafe(file)));
  proto.globTestFiles = async function (...args) {
    const found = await glob.apply(this, args);
    return { testFiles: keep(found.testFiles), typecheckTestFiles: keep(found.typecheckTestFiles) };
  };
}

// Each Vitest project resolves its own config. tc-reporter.mjs reads this list when the run
// ends and keys one cache entry per (project, test file). The plugin is registered here, on
// the root config: Vitest runs a root plugin's configureVitest once for every project,
// including inline ones. A project plugin would miss them.
function recordResolvedProjects() {
  return {
    name: 'testcache:projects',
    configResolved(resolved) {
      mainHooks?.wrapPlugins(resolved?.plugins);
    },
    configureVitest({ project, vitest }) {
      restrictToGivenFiles(project);
      const list = globalThis[Symbol.for('testcache.resolvedProjects')] || [];
      const config = project?.config || {};
      const viteConfig = project?.vite?.config || {};
      // Vitest 5 copies the root setupFiles into an inline project. Vitest 3 and 4 do not, so
      // a project worker would run without tc's hooks and the pair could not be cached. The
      // file is prepended here, once per project, and the transform cache is switched off
      // there too: a project can turn it back on in its own config.
      const setupFile = process.env.TESTCACHE_SETUP_FILE;
      // getRootProject throws while the projects are still being resolved; a project plugin
      // only ever runs for its own project, never for the root.
      let rootProject = null;
      try {
        rootProject = vitest?.getRootProject?.() ?? null;
      } catch {
        rootProject = null;
      }
      if (setupFile && config && project !== rootProject) {
        const own = Array.isArray(config.setupFiles)
          ? config.setupFiles
          : config.setupFiles
            ? [config.setupFiles]
            : [];
        if (!own.includes(setupFile)) {
          config.setupFiles = [setupFile, ...own];
        }
        disableModuleCache(config);
      }
      list.push({
        name: typeof config.name === 'string' ? config.name : config.name?.label || '',
        root: typeof config.root === 'string' ? config.root : '',
        configFile: typeof viteConfig.configFile === 'string' ? viteConfig.configFile : '',
        unreadable: false,
        browser: Boolean(config.browser?.enabled),
      });
      globalThis[Symbol.for('testcache.resolvedProjects')] = list;
      // The root config's own projects are what the reporter refuses when it cannot tell them
      // apart. Reading them here needs no second config load.
      if (vitest?.config) {
        globalThis[Symbol.for('testcache.declaredProjects')] = {
          projects: vitest.config.projects,
          workspace: vitest.config.workspace,
        };
      }
    },
  };
}

// Vitest before 3.1 has no configureVitest hook. tc-reporter.mjs calls this when the run starts,
// before the test files are collected, for what cannot wait: running only the files tc named,
// and leaving custom pools alone.
globalThis[Symbol.for('testcache.configureProjects')] = (vitest) => {
  if (globalThis[Symbol.for('testcache.resolvedProjects')]) return;
  for (const project of vitest?.projects || []) {
    restrictToGivenFiles(project);
    configurePool({ project, vitest });
  }
};

// The pools that run a test file in Node, or that tc refuses by name. Any other pool is a
// custom one: its workers may be another runtime (an edge or worker runtime, a sandbox) where
// Node's hooks do not exist.
const KNOWN_POOLS = new Set(['forks', 'threads', 'vmForks', 'vmThreads', 'browser', 'typescript']);

// tc's setup file is taken out of every project that ends up on a custom pool, and out of
// every project of a run that measures coverage, so its tests run exactly as they do without
// tc (tc's own V8 session would change what the coverage provider sees). They are never cached
// (tc-reporter.mjs says why). A plugin may choose the pool in its own configureVitest, as some
// runtime plugins do, so this one has to run after all the others.
function releaseCustomPools() {
  return { name: 'testcache:custom-pools', enforce: 'post', configureVitest: configurePool };
}

function configurePool({ project, vitest }) {
  const config = project?.config;
  const setupFile = process.env.TESTCACHE_SETUP_FILE;
  if (!setupFile || !config) return;
  const custom = typeof config.pool === 'string' && !KNOWN_POOLS.has(config.pool);
  if (custom || vitest?.config?.coverage?.enabled) {
    if (Array.isArray(config.setupFiles)) {
      config.setupFiles = config.setupFiles.filter((file) => file !== setupFile);
    }
    return;
  }
  if (runsCodeBeforeSetup(config)) preloadWorkers(config);
}

const isFileName = (name) => typeof name === 'string' && /[\\/]/.test(name);

// runsCodeBeforeSetup reports whether code of the project runs in a worker before tc's setup
// file, or beside it. Only then are the hooks preloaded: installing them before Vitest itself
// starts costs tens of milliseconds for every test file.
function runsCodeBeforeSetup(config) {
  return (
    config.sequence?.setupFiles === 'parallel' ||
    isFileName(config.environment) ||
    isFileName(config.runner) ||
    isFileName(config.snapshotEnvironment) ||
    (config.environmentMatchGlobs || []).some(([, name]) => isFileName(name))
  );
}

// preloadWorkers adds tc's preload to the arguments of the project's workers, after the
// project's own. Vitest 3 keeps them per pool.
function preloadWorkers(config) {
  const preload = ['--require', path.join(ownDir, 'tc-preload.cjs')];
  const add = (own) => (own?.includes(preload[1]) ? own : [...(own || []), ...preload]);
  if (Number.parseInt(process.env.TESTCACHE_VITEST_VERSION || '', 10) >= 4) {
    config.execArgv = add(config.execArgv);
    return;
  }
  const poolOptions = { ...config.poolOptions };
  for (const pool of ['forks', 'threads']) {
    poolOptions[pool] = { ...poolOptions[pool], execArgv: add(poolOptions[pool]?.execArgv) };
  }
  config.poolOptions = poolOptions;
}

// A root plugin does not reach an inline project unless the project says `extends: true`, and
// Vitest 3 and 4 do not hand it the root setupFiles either. Each inline project therefore gets
// tc's plugins and setup file itself. A project given as a path or glob is left alone: its
// workers run without tc's hooks, so its files are run and never cached.
function instrumentProject(entry) {
  if (typeof entry === 'function') {
    return async (...args) => instrumentProject(await entry(...args));
  }
  if (!entry || typeof entry !== 'object' || Array.isArray(entry)) {
    return entry;
  }
  const inheritsRoot = entry.extends === true;
  const own = Array.isArray(entry.plugins) ? entry.plugins : entry.plugins ? [entry.plugins] : [];
  const analysis = createAnalysisPlugins(projectRoot, viteMod);
  const added = inheritsRoot ? [] : [analysis.early, recordResolvedProjects()];
  const last = inheritsRoot ? [] : [analysis.late, createTrackJsonPlugin(), releaseCustomPools()];
  return { ...entry, plugins: [...added, ...own, ...last] };
}

for (const key of ['projects', 'workspace']) {
  if (Array.isArray(baseTest[key])) {
    baseTest[key] = baseTest[key].map(instrumentProject);
  }
}

if (process.env.TESTCACHE_PASS_REPORTER_CLI !== '1') {
  const existingReporters = Array.isArray(baseTest.reporters)
    ? baseTest.reporters
    : baseTest.reporters
      ? [baseTest.reporters]
      : ['default'];
  const reporterFile = process.env.TESTCACHE_REPORTER_FILE;
  if (reporterFile) {
    baseTest.reporters = [...existingReporters, reporterFile];
  }
}

const analysis = createAnalysisPlugins(projectRoot, viteMod);

export default defineConfig({
  ...base,
  plugins: [analysis.early, recordResolvedProjects(), ...existingPlugins, analysis.late, createTrackJsonPlugin(), releaseCustomPools()],
  test: baseTest,
});
