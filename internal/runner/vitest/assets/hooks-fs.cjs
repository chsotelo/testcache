// Records the file system calls through which code learns something about the tree. Each
// record says what was learnt, because tc hashes each kind differently:
//   read    the bytes of a file
//   exists  whether something is there
//   mode    the type and permission bits of an entry
//   list    the entries of a directory
//   tree    the entries of a directory and of everything below it
//   link    where a path leads once its symlinks are followed
const nodeModule = require('node:module');
const path = require('node:path');
const { hookFunction, toPathString, mirrorFunction } = require('./hooks-common.cjs');

const O_ACCMODE = 3;

// opensForReading reports whether an open call can see the content the file already had: a
// pure write or a truncating open cannot.
function opensForReading(flags, constants) {
  if (flags === undefined || flags === null || typeof flags === 'function') return true;
  if (typeof flags === 'number') {
    return (flags & O_ACCMODE) !== constants.O_WRONLY && (flags & constants.O_TRUNC) === 0;
  }
  const text = String(flags);
  return text.startsWith('r') || text === 'a+' || text === 'ax+' || text === 'as+';
}

function isRecursive(options) {
  return typeof options === 'object' && options !== null && options.recursive === true;
}

// recordCopy records what a copy takes from its source: a file's bytes, or a whole tree.
function recordCopy(origFs, record, source) {
  const root = toPathString(source);
  if (!root) return;
  let info;
  try {
    info = origFs.statSync(root);
  } catch {
    record('exists', root);
    return;
  }
  if (!info.isDirectory()) {
    record('read', root);
    return;
  }
  record('tree', root);
  for (const entry of origFs.readdirSync(root, { withFileTypes: true, recursive: true })) {
    if (!entry.isDirectory()) record('read', path.join(entry.parentPath || entry.path, entry.name));
  }
}

const SIMPLE_HOOKS = [
  ['read', ['readFile', 'readFileSync', 'createReadStream', 'openAsBlob'], ['readFile']],
  ['exists', ['exists', 'existsSync'], []],
  ['mode', ['stat', 'statSync', 'lstat', 'lstatSync', 'access', 'accessSync'], ['stat', 'lstat', 'access']],
  ['link', ['readlink', 'readlinkSync', 'realpath', 'realpathSync'], ['readlink', 'realpath']],
];

// installFsHooks calls record(kind, path) for every call above made through fs or
// fs/promises, however it was imported.
function installFsHooks(record) {
  const req = nodeModule.createRequire(__filename);
  const fs = req('node:fs');
  const fsp = req('node:fs/promises');
  const origFs = { statSync: fs.statSync.bind(fs), readdirSync: fs.readdirSync.bind(fs) };
  const native = [fs.realpath?.native, fs.realpathSync?.native];

  for (const [kind, sync, async] of SIMPLE_HOOKS) {
    for (const name of sync) hookFunction(fs, name, (args) => record(kind, args[0]));
    for (const name of async) hookFunction(fsp, name, (args) => record(kind, args[0]));
  }
  ['realpath', 'realpathSync'].forEach((name, i) => {
    if (typeof native[i] !== 'function') return;
    fs[name].native = mirrorFunction(
      function tcNativeRealpath(...args) {
        record('link', args[0]);
        return native[i].apply(this, args);
      },
      native[i],
      (args) => record('link', args[0]),
    );
  });
  for (const holder of [fs, fsp]) {
    for (const name of ['readdir', 'opendir', ...(holder === fs ? ['readdirSync', 'opendirSync'] : [])]) {
      hookFunction(holder, name, (args) => record(isRecursive(args[1]) ? 'tree' : 'list', args[0]));
    }
    for (const name of ['open', ...(holder === fs ? ['openSync'] : [])]) {
      hookFunction(holder, name, (args) => {
        if (opensForReading(args[1], fs.constants)) record('read', args[0]);
      });
    }
    for (const name of ['copyFile', 'cp', ...(holder === fs ? ['copyFileSync', 'cpSync'] : [])]) {
      hookFunction(holder, name, (args) => recordCopy(origFs, record, args[0]));
    }
  }
  installRuntimeReaders(req, record);
  nodeModule.syncBuiltinESMExports();
}

// installRuntimeReaders covers what Node reads without going through fs: .env files loaded by
// process.loadEnvFile, native addons and SQLite databases.
function installRuntimeReaders(req, record) {
  hookFunction(process, 'loadEnvFile', (args) => record('read', args[0] ?? '.env'));
  hookFunction(process, 'dlopen', (args) => record('read', args[1]));
  let sqlite = null;
  const emitWarning = process.emitWarning;
  try {
    // Loading node:sqlite prints an experimental warning the project may never have caused.
    process.emitWarning = () => {};
    sqlite = req('node:sqlite');
  } catch {
    sqlite = null;
  } finally {
    process.emitWarning = emitWarning;
  }
  const Database = sqlite?.DatabaseSync;
  if (typeof Database !== 'function') return;
  sqlite.DatabaseSync = new Proxy(Database, {
    construct(target, args, newTarget) {
      if (args[0] !== ':memory:' && args[0] !== '') record('read', args[0]);
      return Reflect.construct(target, args, newTarget);
    },
  });
}

module.exports = { installFsHooks };
