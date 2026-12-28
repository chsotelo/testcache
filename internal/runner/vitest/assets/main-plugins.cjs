// Wraps the hooks of the Vite plugins, to know which module each read of theirs is for.
const fs = require('node:fs');
const path = require('node:path');
const adapter = require('./vitest-worker.cjs');
const { trackedPath, isDirectory, recordModulePath, moduleRecord } = require('./main-records.cjs');
const { state, realpathOr } = require('./main-state.cjs');

const WATCH_PATCHED = Symbol('testcache.watchPatched');

// "file?raw", "?url" and "?inline" are modules made from the bytes of the file.
const CONTENT_QUERY = /[?&](?:raw|url|inline)(?:[&=#]|$)/;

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

function replaceHook(plugin, name, wrap) {
  const hook = plugin[name];
  const handler = typeof hook === 'function' ? hook : hook?.handler;
  if (typeof handler !== 'function' || handler[WATCH_PATCHED]) return;
  const wrapped = wrap(handler);
  wrapped[WATCH_PATCHED] = true;
  try {
    plugin[name] = typeof hook === 'function' ? wrapped : { ...hook, handler: wrapped };
  } catch {
    // A frozen plugin keeps its hook; what it reads goes unattributed.
  }
}

const SETUP_HOOKS = ['config', 'configResolved', 'buildStart', 'resolveId'];

// wrapSetupHooks records what the plugins a config lists read outside load and transform. It
// takes the plugins before Vite collects their hooks, so it keeps the shape Vite accepts:
// nested arrays, promises and falsy entries.
function wrapSetupHooks(plugin) {
  if (Array.isArray(plugin)) return plugin.map(wrapSetupHooks);
  if (typeof plugin?.then === 'function') return plugin.then(wrapSetupHooks);
  if (!plugin) return plugin;
  for (const name of SETUP_HOOKS) {
    const resolving = name === 'resolveId';
    replaceHook(plugin, name, (handler) => function tcSetupHook(...args) {
      const importer = resolving && typeof args[1] === 'string' ? cleanId(args[1]) : '';
      return state.context.run({ setup: true, resolving, importer }, () => handler.apply(this, args));
    });
  }
  return plugin;
}

function wrapHook(plugin, name, idIndex) {
  replaceHook(plugin, name, (handler) => moduleHook(plugin, handler, idIndex));
}

function moduleHook(plugin, handler, idIndex) {
  const plugName = String(plugin.name || '');
  const ownPlugin = adapter.isViteOwnPlugin(plugName);
  const wrapped = function tcModuleHook(...args) {
    const raw = typeof args[idIndex] === 'string' ? args[idIndex] : '';
    const id = cleanId(raw);
    // Vite 6 and older name such a module by its file alone in coverage. Recorded under the
    // full id, the bytes become an input of whoever imports it, not of every user of the file.
    if (CONTENT_QUERY.test(raw) && path.isAbsolute(id) && fs.existsSync(id)) moduleRecord(raw).reads.add(id);
    patchWatchFile(this);
    return state.context.run({ id, file: id, plugin: plugName, ownPlugin }, () => handler.apply(this, args));
  };
  return wrapped;
}

// wrapPlugins attributes what each load and transform reads to the module being processed.
function wrapPlugins(plugins) {
  for (const plugin of plugins || []) {
    if (!plugin || String(plugin.name || '').startsWith('testcache:')) continue;
    wrapHook(plugin, 'load', 0);
    wrapHook(plugin, 'transform', 1);
  }
}

module.exports = { wrapPlugins, wrapSetupHooks };
