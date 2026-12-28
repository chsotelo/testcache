// Sorts what the main process reads into the inputs of a module and those of the whole run.
const fs = require('node:fs');
const path = require('node:path');
const { existedBeforeRun, toPathString, hookFunction, NODE_MODULES } = require('./hooks-common.cjs');
const adapter = require('./vitest-worker.cjs');
const { calledByProject, calledByPlugin, anyLibrary } = require('./main-callers.cjs');
const { state, within } = require('./main-state.cjs');

const CONTENT_KINDS = new Set(['read', 'list', 'tree']);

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
    if (context?.setup) {
      recordSetupRead(context, kind, abs);
    } else if (context) {
      recordModulePath(context, kind, abs);
    } else if (calledByProject(anyLibrary)) {
      // Asking whether a directory exists does not reveal what is in it.
      if (!CONTENT_KINDS.has(kind) && isDirectory(abs)) return;
      notePresent(abs);
      for (const p of kind === 'tree' ? directoriesOf(abs) : [abs]) state.files.add(p);
    } else if (state.resolvingProjects && calledByPlugin()) {
      recordSetupRead({ resolving: true, unwrapped: true }, kind, abs);
    }
  } finally {
    recording = false;
  }
}

// While a plugin starts, a listing or a check for a file shapes what it serves as much as a
// read does: a virtual module of route names reads no route.
function recordSetupLook(kind, abs) {
  if (kind !== 'tree' && kind !== 'list' && isDirectory(abs)) return;
  notePresent(abs);
  for (const p of kind === 'tree' ? directoriesOf(abs) : [abs]) state.files.add(p);
}

// What a plugin's config or resolve hook reads shapes every module, and the file may be read
// through a library the stack walk would take for the bundler's own. Resolving looks at many
// paths that only say where an import led, so only contents count there.
function recordSetupRead(context, kind, abs) {
  if (abs === context.importer || adapter.isTimestampedConfig(abs)) return;
  if (kind !== 'read') {
    if (!context.resolving) recordSetupLook(kind, abs);
    return;
  }
  // Manifests read while resolving are followed per module; which of them get read here
  // depends on the files of this run.
  if (context.resolving && path.basename(abs) === 'package.json') return;
  notePresent(abs);
  state.files.add(abs);
  // A plugin that reads sources while it starts (auto-import generators) scanned a directory
  // for them: a file added beside them changes what it generates.
  if ((!context.resolving || context.unwrapped) && SOURCE_FILE.test(abs) && !DECLARATION.test(abs)) {
    const dir = path.dirname(abs);
    notePresent(dir);
    state.files.add(dir);
  }
}

// Plugins such as auto-import generators rewrite a declaration file on every start and read it
// back to merge. Nothing executes a declaration, so one this process wrote is its output, not
// an input: kept, its new timestamp would leave every run uncached.
const SOURCE_FILE = /\.(?:[cm]?[jt]sx?|vue|svelte)$/;

const DECLARATION = /\.d(?:\.[\w-]+)?\.[cm]?ts$/;

function noteWrite(raw) {
  const file = toPathString(raw);
  if (file && DECLARATION.test(file)) state.written.add(path.resolve(file));
}

function installWriteHooks() {
  for (const [holder, name] of [
    [fs, 'writeFileSync'],
    [fs, 'writeFile'],
    [fs.promises, 'writeFile'],
  ]) {
    hookFunction(holder, name, (args) => noteWrite(args[0]));
  }
}

function notePresent(abs) {
  if (!state.present.has(abs) && existedBeforeRun(abs)) state.present.add(abs);
}

function recordModulePath(context, kind, abs) {
  if (!CONTENT_KINDS.has(kind) || abs === context.file) return;
  const listing = kind !== 'read';
  if (listing && context.ownPlugin && !adapter.isListingPlugin(context.plugin)) return;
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

// withoutRecording runs fn without taking its reads for the project's.
function withoutRecording(fn) {
  recording = true;
  try {
    return fn();
  } finally {
    recording = false;
  }
}

module.exports = { trackedPath, isDirectory, recordMainPath, recordModulePath, moduleRecord, installWriteHooks, withoutRecording };
