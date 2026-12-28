// What the Vite main process reads, spawns and connects to on behalf of the project. The
// workers cannot see any of it. Two kinds of read are told apart:
//   - inside a plugin's load or transform of a module, the file read is an input of that
//     module (a CSS @import, a Sass partial, a data file a plugin loads);
//   - outside, a read made by project code (the config, globalSetup and what they call) is an
//     input of the whole run. Reads of Vite, Vitest and their bundlers are their own business.
const fs = require('node:fs');
const path = require('node:path');
const { installFsHooks } = require('./hooks-fs.cjs');
const guard = require('./hooks-guard.cjs');
const { installEnvHook } = require('./hooks-env.cjs');
const { hookFunction } = require('./hooks-common.cjs');
const { calledByProject, calledByPlugin, isRunner, anyLibrary } = require('./main-callers.cjs');
const { wrapPlugins, wrapSetupHooks } = require('./main-plugins.cjs');
const { recordMainPath, installWriteHooks, withoutRecording } = require('./main-records.cjs');
const { state, realpathOr } = require('./main-state.cjs');

function watchProjectResolution(on) {
  state.resolvingProjects = on;
}

// While configs load, only libraries that exist to run something are followed: tools open
// connections and start processes of their own there. Afterwards globalSetup runs, and a
// database driver or an SDK it calls acts for it, as for a plugin hook written in the project.
function refuse(reason) {
  const through = state.configLoaded && !state.resolvingProjects ? anyLibrary : isRunner;
  if (calledByProject(through)) state.refusals.add(reason);
}

function installRequestHooks() {
  const network = (target) => refuse(`the config or globalSetup opened a connection: ${target}`);
  // Judged where connect is called: by the time the handle connects, net has deferred it and
  // no caller is left on the stack.
  guard.installNetworkHooks({ network, atCall: true });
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
  installWriteHooks();
  installRequestHooks();
  installFsHooks(recordMainPath);
}

// watchEnv records the variables project code reads by name from now on: plugin hooks and
// globalSetup, after the config has loaded.
function watchEnv(recordKey) {
  state.configLoaded = true;
  installEnvHook(process.env, (key) => {
    if (calledByProject(() => false) || (state.resolvingProjects && calledByPlugin())) recordKey(key);
  });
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

// collect returns what the run saw, given the module graphs of the run: files every test
// depends on, what each module read, and the reasons nothing may be cached.
function collect(graphs) {
  const modules = new Map();
  const files = new Set(state.files);
  withoutRecording(() => {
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
  });
  const inputs = (list) => [...list].filter((file) => !state.written.has(file));
  return { files: inputs(files), modules, present: inputs(state.present), refusals: [...state.refusals] };
}

module.exports = { install, watchEnv, watchProjectResolution, wrapPlugins, wrapSetupHooks, collect };
