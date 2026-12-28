// Everything tc relies on in Vitest's main process that is internal to Vitest or Vite: the
// shapes of projects, servers, module graphs and the resolved config. Each function finds the
// shape it knows or names the capability that is missing. docs/development.md lists them.
import { createRequire } from 'node:module';
import path from 'node:path';
import { toList } from './main-util.mjs';

const shared = createRequire(import.meta.url)('./vitest-worker.cjs');
export const { missingCapability, parseVersion, isViteOwnPlugin, isBundledConfig, codeBeforeSetup } = shared;

// wrapper.config.mjs and the reporter can be two instances of this module: what is missing is
// kept on the process.
const MISSING_KEY = Symbol.for('testcache.missingCapabilities');
const missingState = () => (globalThis[MISSING_KEY] ||= { run: '', projects: new WeakMap() });

export function markRunMissing(capability) {
  missingState().run ||= missingCapability(capability);
}

function markProjectMissing(project, capability) {
  missingState().projects.set(project, missingCapability(capability));
}

// ---- checks ----

export function checkRun(vitest) {
  if (missingState().run) return missingState().run;
  const known = vitest?.config && Array.isArray(vitest.projects) && vitest.vite?.config;
  return known ? '' : missingCapability('vitest-state');
}

const hasModuleGraphList = (server) =>
  typeof server?.environments?.__vitest__?.moduleGraph?.idToModuleMap?.values === 'function';
const hasRunnerCache = (runner) => typeof runner?.moduleCache?.keys === 'function';

export function checkProject(project) {
  const config = project?.config;
  // A project without a config is refused as unreadable by its report.
  if (!config) return '';
  const marked = missingState().projects.get(project);
  if (marked) return marked;
  if (typeof config.pool !== 'string' || !Array.isArray(config.include)) return missingCapability('resolved-config');
  if (!project.vite?.config) return missingCapability('project-vite-config');
  // What globalSetup imports is only listed by the main process's module graph or runner.
  if (toList(config.globalSetup).length > 0 && !hasModuleGraphList(project.vite) && !hasRunnerCache(project.runner)) {
    return missingCapability('main-module-list');
  }
  return '';
}

// ---- projects ----

export const projectsOf = (vitest) => toList(vitest?.projects);

// getRootProject throws while the projects are still being resolved; a project plugin only
// ever runs for its own project, never for the root.
export function rootProjectOf(vitest) {
  try {
    return vitest?.getRootProject?.() ?? null;
  } catch {
    return null;
  }
}

// restrictToFiles narrows what the project's class globs to the files `keep` accepts. Every
// project of the run shares the class, so it is patched once.
export function restrictToFiles(project, keep) {
  const proto = project && Object.getPrototypeOf(project);
  const key = Symbol.for('testcache.onlyFiles');
  if (typeof proto?.globTestFiles !== 'function') {
    if (project) markProjectMissing(project, 'glob-test-files');
    return;
  }
  if (proto[key]) return;
  proto[key] = true;
  const glob = proto.globTestFiles;
  proto.globTestFiles = async function (...args) {
    const found = await glob.apply(this, args);
    return { testFiles: keep(found.testFiles), typecheckTestFiles: keep(found.typecheckTestFiles) };
  };
}

// ---- resolved config ----

export const moduleCacheOn = (config) => config.fsModuleCache === true || config.experimental?.fsModuleCache === true;
export const poolIsolates = (config, pool) => config.isolate !== false && config.poolOptions?.[pool]?.isolate !== false;
export const definesOf = (config) => config.defines ?? config.define ?? null;
export const inlinedDepsOf = (config) => config.deps?.inline ?? null;

// addWorkerArgs appends arguments of the project's workers after its own. Vitest 3 keeps them
// per pool.
export function addWorkerArgs(config, args, major) {
  const add = (own) => (own?.includes(args[1]) ? own : [...(own || []), ...args]);
  if (major >= 4) {
    config.execArgv = add(config.execArgv);
    return;
  }
  const poolOptions = { ...config.poolOptions };
  for (const pool of ['forks', 'threads']) {
    poolOptions[pool] = { ...poolOptions[pool], execArgv: add(poolOptions[pool]?.execArgv) };
  }
  config.poolOptions = poolOptions;
}

// ---- Vite servers and module graphs ----

const serversOf = (vitest) => [vitest?.vite, ...projectsOf(vitest).map((project) => project?.vite)];
const environmentsOf = (server) => Object.values(server?.environments || {});

// importedFiles is what Vite resolved a module to import, aliases included.
export function importedFiles(vitest, file) {
  const out = [];
  for (const server of serversOf(vitest)) {
    for (const environment of environmentsOf(server)) {
      for (const mod of environment?.moduleGraph?.getModulesByFile?.(file) || []) {
        for (const imported of mod.importedModules || []) {
          if (imported.file) out.push(imported.file);
        }
      }
    }
  }
  return out;
}

export function moduleGraphs(vitest) {
  const graphs = new Set();
  for (const server of serversOf(vitest)) {
    for (const environment of environmentsOf(server)) graphs.add(environment?.moduleGraph);
    graphs.add(server?.moduleGraph);
  }
  graphs.delete(undefined);
  return [...graphs];
}

// The modules a server's own runner loaded in this process: globalSetup files and what they
// import. Not the ssr module graph: it also holds every module served to the workers.
export function mainGraphFiles(server) {
  const modules = server?.environments?.__vitest__?.moduleGraph?.idToModuleMap;
  return Array.from(modules?.values() || [], (mod) => mod.file || mod.id);
}

// Vitest 3 runs globalSetup files (and what they import) through vite-node in this process.
export const runnerFiles = (runner) => (hasRunnerCache(runner) ? Array.from(runner.moduleCache.keys()) : []);

// staticImportGraph is the graph a test module was imported through, or null. Vitest 3 has no
// viteEnvironment on a test module: its server keeps one graph for the project.
export function staticImportGraph(testModule) {
  const graph = testModule?.viteEnvironment?.moduleGraph ?? testModule?.project?.vite?.moduleGraph;
  return typeof graph?.getModuleById === 'function' ? graph : null;
}

export const isTypecheckModule = (testModule) =>
  testModule.task?.pool === 'typescript' || testModule.task?.meta?.typecheck === true;

// ---- plugins of an already created server ----

// Vite's own transforms that rewrite what the project wrote: the late analysis goes before.
const REWRITING_PLUGIN = /^(?:vite|builtin|native):(?:[\w-]*import-glob|define|css-post|import-analysis)/;
const BUNDLED_PLUGIN = /^(?:vite|vitest|builtin|native|testcache):|^alias$/;

export const projectPluginsOf = (server) =>
  server.config.plugins.filter((plugin) => !BUNDLED_PLUGIN.test(plugin?.name || ''));
export const hasPlugin = (project, name) =>
  Boolean(project?.vite?.config?.plugins?.some((plugin) => plugin?.name === name));
export const serverEnvironments = (server) => Object.values(server.environments);

// addTransformPlugins places the plugins where a listed config would have had them, and checks
// that Vite picked them up: it sorts the hooks once, on first use. False when it cannot.
export function addTransformPlugins(environment, { early, late, trackJson }) {
  const plugins = environment?.plugins;
  const container = environment?.pluginContainer;
  if (!Array.isArray(plugins) || typeof container?.getSortedPlugins !== 'function') return false;
  if (!plugins.includes(early)) {
    const at = plugins.findIndex((plugin) => REWRITING_PLUGIN.test(plugin?.name || ''));
    if (at === -1) return false;
    plugins.splice(at, 0, late);
    plugins.unshift(early);
    plugins.push(trackJson);
  }
  const sorted = container.getSortedPlugins('transform');
  return [early, late, trackJson].every((plugin) => sorted.includes(plugin));
}

// ---- loading the config ----

// The package directory of the vite entry module, <package>/dist/node/index.js.
export const vitePackageDir = (entry) => path.resolve(entry, '..', '..', '..');

// The parsers tc's analysis reads modules with. Without one it would see no import at all.
export const hasParser = (vite) => typeof vite?.parseSync === 'function' || typeof vite?.parseAstAsync === 'function';

const VITE_PACKAGE_SEGMENT = '/node_modules/vite/';

// True when the read comes from Vite resolving a config on its own: resolveConfig calls
// loadEnv, which copies the whole environment to pick the VITE_ variables. `ownURL` is the
// directory of tc's own files, whose frames are skipped.
export function readByViteResolvingAConfig(ownURL) {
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
  const [reader, caller] = sites.filter((site) => !(site.getFileName() || '').startsWith(ownURL));
  const inVite = (site) => (site?.getFileName() || '').includes(VITE_PACKAGE_SEGMENT);
  return (
    inVite(reader) && inVite(caller) && reader.getFunctionName() === 'loadEnv' && caller.getFunctionName() === 'resolveConfig'
  );
}

// The options Vite's import-glob plugin resolves an aliased pattern with.
export const globResolveOptions = (isSubImportsPattern) => ({ custom: { 'vite:import-glob': { isSubImportsPattern } } });

const JSON_NAMED_EXPORT = /^export const ([\w$]+) = /gm;

// readJsonModule splits the module Vite's JSON plugin makes into its named exports and a
// function body that returns the default one. The caller checks the body against the file.
export function readJsonModule(code) {
  const names = Array.from(code.matchAll(JSON_NAMED_EXPORT), (m) => m[1]);
  const body = code.replace(JSON_NAMED_EXPORT, 'const $1 = ').replace(/^export default /m, 'return ');
  return { names, body };
}
