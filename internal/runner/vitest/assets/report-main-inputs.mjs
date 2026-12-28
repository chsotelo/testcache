// Files and env vars read by the Vite main process, where the worker hooks cannot see them.
import fs from 'node:fs';
import path from 'node:path';
import { NODE_MODULES_SEGMENT, SOURCE_EXTS, cleanModuleFile, envDirOf, isFile, projectLabel, realpathSafe, toList } from './main-util.mjs';
import { importedFiles, mainGraphFiles, projectsOf, runnerFiles } from './vitest-main.mjs';

const RELATIVE_IMPORT = /(?:\bfrom\s*|\bimport\s*\(?\s*|\brequire\s*\(\s*)['"](\.{1,2}\/[^'"]*)['"]/g;

// relativeImports reads the files a module imports by relative path. Vitest loads some config
// files through Node itself, where no module graph records what they import.
function relativeImports(file) {
  let source;
  try {
    source = fs.readFileSync(file, 'utf8');
  } catch {
    return [];
  }
  const out = [];
  for (const [, spec] of source.matchAll(RELATIVE_IMPORT)) {
    const base = path.resolve(path.dirname(file), spec);
    const found = [...SOURCE_EXTS.map((ext) => base + ext), ...SOURCE_EXTS.slice(1).map((ext) => path.join(base, `index${ext}`))]
      .find(isFile);
    if (found) out.push(found);
  }
  return out;
}

// configFiles lists the project files a config names for Vitest to load in the workers
// (runner, environment, serializers...), with everything they import.
function configFiles(vitest) {
  const queue = [];
  for (const config of [vitest.config, ...projectsOf(vitest).map((project) => project?.config)]) {
    if (!config) continue;
    const named = [
      config.runner,
      config.environment,
      config.diff,
      config.snapshotEnvironment,
      config.snapshotOptions?.snapshotEnvironment,
      ...toList(config.snapshotSerializers),
    ];
    for (const value of named) {
      if (typeof value !== 'string' || !/[\\/]/.test(value)) continue;
      const file = path.resolve(config.root || process.cwd(), value);
      const found = [
        ...SOURCE_EXTS.map((ext) => file + ext),
        ...SOURCE_EXTS.slice(1).map((ext) => path.join(file, `index${ext}`)),
      ].find(isFile);
      if (found) queue.push(found);
    }
  }
  return importClosure(vitest, queue);
}

// importClosure is the files given and everything of the project they import.
function importClosure(vitest, files) {
  const queue = [...files];
  const seen = new Set();
  for (let next = 0; next < queue.length; next++) {
    const file = queue[next];
    if (seen.has(file) || file.includes(NODE_MODULES_SEGMENT)) continue;
    seen.add(file);
    queue.push(...relativeImports(file), ...importedFiles(vitest, file));
  }
  return [...seen];
}

// What a project's globalSetup loads. Read from the sources too: a run in which the project
// runs no file does not load it, and its inputs must stay the same.
function globalSetupFiles(vitest, project) {
  const root = project?.config?.root || process.cwd();
  const entries = toList(project?.config?.globalSetup).map((file) => path.resolve(root, file));
  return [...importClosure(vitest, entries.filter(isFile)), ...mainGraphFiles(project?.vite)];
}

// collectMainInputs lists the config's own imports, globalSetup files and what they import, and configured setupFiles.
export function collectMainInputs(vitest, runtimeDir, seen) {
  if (!vitest) return undefined;
  const configLoad = globalThis[Symbol.for('testcache.configLoad')];
  if (!configLoad) return undefined;
  const ownSetup = process.env.TESTCACHE_SETUP_FILE ? realpathSafe(process.env.TESTCACHE_SETUP_FILE) : '';
  const keep = (item) => {
    const file = typeof item === 'string' ? cleanModuleFile(item) : null;
    if (
      file &&
      file !== ownSetup &&
      !file.includes(`${path.sep}node_modules${path.sep}`) &&
      !(runtimeDir && file.startsWith(runtimeDir + path.sep))
    ) {
      return file;
    }
    return null;
  };
  // What a named project loads on its own (its config file, its setup and globalSetup files and
  // what its runner imported for them) is an input of that project only: it is reported under
  // the project's name. A run filtered with --project resolves only some projects, and keeping
  // their files out of the shared set keeps the shared set the same for every filter.
  // Everything else, including the single unnamed project of a suite without projects, is
  // shared by the whole run, as before projects were cached.
  const raw = [...configLoad.dependencies, ...(seen?.files || []), ...configFiles(vitest)];
  raw.push(...toList(vitest.config?.globalSetup), ...toList(vitest.config?.setupFiles));
  raw.push(...mainGraphFiles(vitest.vite), ...globalSetupFiles(vitest, { config: vitest.config }));
  raw.push(...runnerFiles(vitest.runner));
  const perProject = {};
  for (const project of toList(vitest.projects)) {
    const own = [
      ...toList(project?.config?.globalSetup),
      ...globalSetupFiles(vitest, project),
      ...toList(project?.config?.setupFiles),
      ...runnerFiles(project?.runner),
      // The config file of a project given as a path, and what it imports.
      ...toList(project?.vite?.config?.configFileDependencies),
    ];
    const configFile = project?.vite?.config?.configFile;
    const name = projectLabel(project?.config);
    if (!name) {
      raw.push(...own);
      if (typeof configFile === 'string') raw.push(configFile);
      continue;
    }
    if (typeof configFile === 'string') own.push(configFile);
    const kept = new Set();
    for (const item of own) {
      const file = keep(item);
      if (file) kept.add(file);
    }
    perProject[name] = kept;
  }
  const files = new Set();
  for (const item of raw) {
    const file = keep(item);
    if (file) files.add(file);
  }
  // A file the whole run already depends on needs no second mention under a project.
  for (const name of Object.keys(perProject)) {
    perProject[name] = Array.from(perProject[name]).filter((file) => !files.has(file)).sort();
  }
  return {
    files: Array.from(files).sort(),
    // A config may point "root" away from the directory Vitest was started in.
    root: typeof vitest.vite?.config?.root === 'string' ? vitest.vite.config.root : '',
    envDir: envDirOf(vitest.vite),
    envKeys: configLoad.envKeys,
    perProject,
    // Only the root config's triggers apply; null means unknown.
    forceRerunTriggers: Array.isArray(vitest.config?.forceRerunTriggers)
      ? vitest.config.forceRerunTriggers.map(String).filter((pattern) => pattern !== ownSetup)
      : null,
  };
}
