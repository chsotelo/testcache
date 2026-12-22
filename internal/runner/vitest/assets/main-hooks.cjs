// What the Vite main process reads, spawns and connects to on behalf of the project. The
// workers cannot see any of it. Two kinds of read are told apart:
//   - inside a plugin's load or transform of a module, the file read is an input of that
//     module (a CSS @import, a Sass partial, a data file a plugin loads);
//   - outside, a read made by project code (the config, globalSetup and what they call) is an
//     input of the whole run. Reads of Vite, Vitest and their bundlers are their own business.
const { AsyncLocalStorage } = require('node:async_hooks');
const fs = require('node:fs');
const path = require('node:path');
const common = require('./hooks-common.cjs');
const { installFsHooks } = require('./hooks-fs.cjs');
const guard = require('./hooks-guard.cjs');
const { installEnvHook } = require('./hooks-env.cjs');

const { existedBeforeRun, toPathString, callerFiles, hookFunction, NODE_MODULES } = common;

const STATE_KEY = Symbol.for('testcache.mainHooks');
const WATCH_PATCHED = Symbol('testcache.watchPatched');
const STACK_DEPTH = 40;
const TOOLING = /^(?:vite|vitest|vite-node|rollup|rolldown|esbuild|tsconfck|postcss-load-config|lilconfig|@vitest\/.+|@rollup\/.+|@rolldown\/.+|@esbuild\/.+)$/;
// Libraries that only start a process or a request for their caller.
const RUNNERS = /^(?:execa|cross-spawn|tinyexec|nano-spawn|tinyspawn|zx|shelljs|node-fetch|cross-fetch|undici|axios|got|ky|ofetch|follow-redirects)$/;
// "file?raw", "?url" and "?inline" are modules made from the bytes of the file.
const CONTENT_QUERY = /[?&](?:raw|url|inline)(?:[&=#]|$)/;
const CONTENT_KINDS = new Set(['read', 'list', 'tree']);
// Vite's plugins list directories to resolve and to glob, which tc follows on its own.
const LISTING_PLUGINS = new Set(['vite:css', 'vite:css-post', 'vite:dynamic-import-vars']);

// Vitest loads this once per project: one state for the process.
const state = (globalThis[STATE_KEY] ||= {
  context: new AsyncLocalStorage(),
  modules: new Map(),
  files: new Set(),
  present: new Set(),
  refusals: new Set(),
  installed: false,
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

function packageOf(file) {
  const at = file.lastIndexOf(NODE_MODULES);
  if (at === -1) return '';
  const parts = file.slice(at + NODE_MODULES.length).split(path.sep);
  return parts[0].startsWith('@') ? `${parts[0]}/${parts[1]}` : parts[0];
}

// calledByProject walks up the stack to the first frame that decides: project code, or a
// package that acts on its own. `through` names the packages that merely pass a call on.
function calledByProject(through) {
  for (const file of callerFiles(STACK_DEPTH)) {
    if (file.includes(`${path.sep}.vite-temp${path.sep}`) || file.includes('.timestamp-')) return true;
    const pkg = packageOf(file);
    if (!pkg) return true;
    if (TOOLING.test(pkg) || !through(pkg)) return false;
  }
  return false;
}

const isRunner = (pkg) => RUNNERS.test(pkg);
const anyLibrary = () => true;

function trackedPath(raw) {
  const p = toPathString(raw);
  if (!p) return null;
  const abs = path.resolve(p);
  if (abs.includes(`${NODE_MODULES}`) || abs.endsWith(`${path.sep}node_modules`)) return null;
  if (!within(state.repoRoot, abs) || (state.runtimeDir && within(state.runtimeDir, abs))) return null;
  return abs;
}

// directoriesOf lists dir and every directory below it, which is what a recursive listing saw.
function directoriesOf(dir, out = [dir]) {
  let entries;
  try {
    entries = fs.readdirSync(dir, { withFileTypes: true });
  } catch {
    return out;
  }
  for (const entry of entries) {
    if (!entry.isDirectory() || entry.name === 'node_modules' || entry.name === '.git') continue;
    const child = path.join(dir, entry.name);
    out.push(child);
    directoriesOf(child, out);
  }
  return out;
}

const isDirectory = (p) => {
  try {
    return fs.statSync(p).isDirectory();
  } catch {
    return false;
  }
};

let recording = false;

function recordMainPath(kind, raw) {
  if (recording || kind === 'link') return;
  recording = true;
  try {
    const abs = trackedPath(raw);
    if (!abs) return;
    const context = state.context.getStore();
    if (context) {
      recordModulePath(context, kind, abs);
    } else if (calledByProject(anyLibrary)) {
      // Asking whether a directory exists does not reveal what is in it.
      if (!CONTENT_KINDS.has(kind) && isDirectory(abs)) return;
      notePresent(abs);
      for (const p of kind === 'tree' ? directoriesOf(abs) : [abs]) state.files.add(p);
    }
  } finally {
    recording = false;
  }
}

function notePresent(abs) {
  if (!state.present.has(abs) && existedBeforeRun(abs)) state.present.add(abs);
}

function recordModulePath(context, kind, abs) {
  if (!CONTENT_KINDS.has(kind) || abs === context.file) return;
  const listing = kind !== 'read';
  if (listing && context.ownPlugin && !LISTING_PLUGINS.has(context.plugin)) return;
  const facts = moduleRecord(context.id);
  notePresent(abs);
  if (!listing) {
    facts.reads.add(abs);
    return;
  }
  for (const dir of kind === 'tree' ? directoriesOf(abs) : [abs]) facts.lists.add(dir);
}

function moduleRecord(id) {
  let record = state.modules.get(id);
  if (!record) {
    record = { reads: new Set(), lists: new Set() };
    state.modules.set(id, record);
  }
  return record;
}

function refuse(reason) {
  if (calledByProject(isRunner)) state.refusals.add(reason);
}

function installRequestHooks() {
  const network = (target) => refuse(`the config or globalSetup opened a connection: ${target}`);
  guard.installNetworkHooks({ network });
  for (const name of ['node:http', 'node:https']) {
    const mod = require(name);
    for (const method of ['request', 'get']) {
      hookFunction(mod, method, (args) => network(String(args[0]?.href || args[0]?.host || args[0])));
    }
  }
  hookFunction(globalThis, 'fetch', (args) => network(String(args[0]?.url || args[0])));
  require('node:module').syncBuiltinESMExports();
}

// install observes the main process. It has to run before the project config is loaded.
function install({ repoRoot, runtimeDir }) {
  if (state.installed) return;
  state.installed = true;
  state.repoRoot = realpathOr(repoRoot);
  state.runtimeDir = runtimeDir ? realpathOr(runtimeDir) : '';
  const spawn = (reason) => refuse(`the config or globalSetup ${reason}`);
  guard.installChildProcessHooks({ refuse: spawn });
  guard.installWorkerThreadsHooks({ refuse: spawn });
  installRequestHooks();
  installFsHooks(recordMainPath);
}

// watchEnv records the variables project code reads by name from now on: plugin hooks and
// globalSetup, after the config has loaded.
function watchEnv(recordKey) {
  installEnvHook(process.env, (key) => {
    if (!key.startsWith('tc:') && calledByProject(() => false)) recordKey(key);
  });
}

function cleanId(id) {
  const at = id.search(/[?#]/);
  const clean = at > 0 ? id.slice(0, at) : id;
  return path.isAbsolute(clean) && !clean.includes('\0') ? realpathOr(clean) : id;
}

function patchWatchFile(context) {
  const orig = context?.addWatchFile;
  if (typeof orig !== 'function' || context[WATCH_PATCHED]) return;
  try {
    context.addWatchFile = function tcAddWatchFile(file, ...rest) {
      const abs = trackedPath(file);
      const active = state.context.getStore();
      if (abs && active) recordModulePath(active, isDirectory(abs) ? 'list' : 'read', abs);
      return orig.call(this, file, ...rest);
    };
    context[WATCH_PATCHED] = true;
  } catch {
    // A frozen context: the reads made through fs are still seen.
  }
}

function wrapHook(plugin, name, idIndex) {
  const hook = plugin[name];
  const handler = typeof hook === 'function' ? hook : hook?.handler;
  if (typeof handler !== 'function' || handler[WATCH_PATCHED]) return;
  const plugName = String(plugin.name || '');
  const ownPlugin = plugName.startsWith('vite:') || plugName.startsWith('builtin:') || plugName === 'alias';
  const wrapped = function tcModuleHook(...args) {
    const raw = typeof args[idIndex] === 'string' ? args[idIndex] : '';
    const id = cleanId(raw);
    // Vite 6 and older name such a module by its file alone in coverage. Recorded under the
    // full id, the bytes become an input of whoever imports it, not of every user of the file.
    if (CONTENT_QUERY.test(raw) && path.isAbsolute(id) && fs.existsSync(id)) moduleRecord(raw).reads.add(id);
    patchWatchFile(this);
    return state.context.run({ id, file: id, plugin: plugName, ownPlugin }, () => handler.apply(this, args));
  };
  wrapped[WATCH_PATCHED] = true;
  try {
    plugin[name] = typeof hook === 'function' ? wrapped : { ...hook, handler: wrapped };
  } catch {
    // A frozen plugin keeps its hook; what it reads goes unattributed.
  }
}

// wrapPlugins attributes what each load and transform reads to the module being processed.
function wrapPlugins(plugins) {
  for (const plugin of plugins || []) {
    if (!plugin || String(plugin.name || '').startsWith('testcache:')) continue;
    wrapHook(plugin, 'load', 0);
    wrapHook(plugin, 'transform', 1);
  }
}

function moduleGraphs(vitest) {
  const servers = [vitest?.vite, ...(vitest?.projects || []).map((project) => project?.vite)];
  const graphs = new Set();
  for (const server of servers) {
    for (const environment of Object.values(server?.environments || {})) graphs.add(environment?.moduleGraph);
    graphs.add(server?.moduleGraph);
  }
  graphs.delete(undefined);
  return [...graphs];
}

// realImporters finds the project files that import a virtual module, through any chain of
// other virtual ones: V8 coverage cannot name a virtual module, so its reads are theirs.
function realImporters(graphs, id) {
  const found = new Set();
  const seen = new Set();
  const queue = graphs.map((graph) => graph.getModuleById?.(id)).filter(Boolean);
  for (let next = 0; next < queue.length; next++) {
    for (const importer of queue[next].importers || []) {
      if (seen.has(importer)) continue;
      seen.add(importer);
      const file = importer.file;
      if (file && !String(importer.id).includes('\0') && fs.existsSync(file)) found.add(realpathOr(file));
      else queue.push(importer);
    }
  }
  return [...found];
}

// collect returns what the run saw: files every test depends on, what each module read, and
// the reasons nothing may be cached.
function collect(vitest) {
  const modules = new Map();
  const files = new Set(state.files);
  const graphs = moduleGraphs(vitest);
  recording = true;
  try {
    for (const [id, record] of state.modules) {
      if (record.reads.size === 0 && record.lists.size === 0) continue;
      const owners = path.isAbsolute(id) && fs.existsSync(id) ? [id] : realImporters(graphs, id);
      if (owners.length === 0) {
        for (const p of [...record.reads, ...record.lists]) files.add(p);
        continue;
      }
      for (const owner of owners) {
        const merged = modules.get(owner) || { reads: new Set(), lists: new Set() };
        for (const p of record.reads) merged.reads.add(p);
        for (const p of record.lists) merged.lists.add(p);
        modules.set(owner, merged);
      }
    }
  } finally {
    recording = false;
  }
  return { files: [...files], modules, present: [...state.present], refusals: [...state.refusals] };
}

module.exports = { install, watchEnv, wrapPlugins, collect };
