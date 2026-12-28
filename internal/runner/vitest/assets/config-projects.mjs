// Puts tc's plugins, setup file and file restriction on every Vitest project of the run, and
// keeps the description of each for the reporter.
import fs from 'node:fs';
import path from 'node:path';
import { createAnalysisPlugins } from './analysis.mjs';
import { configurePool, releaseCustomPools, vitestMajor } from './config-pools.mjs';
import { createTrackJsonPlugin } from './config-track-json.mjs';
import { envDirOf, projectLabel, realpathSafe } from './main-util.mjs';
import { attachProjectPlugins, hasTcPlugins } from './project-attach.mjs';
import { projectsOf, restrictToFiles, rootProjectOf } from './vitest-main.mjs';

// Vitest can keep transformed modules on disk and reuse them in later runs (on by default
// from Vitest 5, `experimental.fsModuleCache` before). A module served from that cache never
// reaches a plugin's transform hook, which is where tc reads import.meta.glob calls, bare
// imports and vi.mock calls: the run would pass with those inputs unrecorded.
// It is switched off for the runs tc starts; tc-reporter.mjs refuses to cache if it is
// still on (a CLI flag wins over this file).
export function disableModuleCache(testConfig) {
  const major = vitestMajor();
  if (Number.isNaN(major) || major >= 5) {
    testConfig.fsModuleCache = false;
  }
  if (testConfig.experimental?.fsModuleCache) {
    testConfig.experimental = { ...testConfig.experimental, fsModuleCache: false };
  }
}

// tc names the exact files of a run. A path handed to Vitest as a filter would also select
// every file whose path contains it, so the glob result is narrowed instead.
function restrictToGivenFiles(project) {
  const list = process.env.TESTCACHE_ONLY_FILES;
  if (!list) return;
  const only = new Set(JSON.parse(fs.readFileSync(list, 'utf8')));
  restrictToFiles(project, (files) => files.filter((file) => only.has(realpathSafe(file))));
}

// The .env files Vite could have read for a project. On a project's first run tc does not know
// its root beforehand, so only this list tells that one of them was deleted during the run.
function presentEnvFiles(dirs, mode) {
  const names = ['.env', '.env.local', `.env.${mode}`, `.env.${mode}.local`];
  const found = new Set();
  for (const dir of dirs) {
    if (typeof dir !== 'string' || !dir) continue;
    for (const name of names) {
      const file = path.join(dir, name);
      if (fs.existsSync(file)) found.add(file);
    }
  }
  return [...found];
}

// projectInstrumentation is what the config needs to instrument the projects of one run.
export function projectInstrumentation({ mainHooks, projectRoot, viteMod, endProjectResolution }) {
  const analysisPlugins = () => createAnalysisPlugins(projectRoot, viteMod);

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
      configureVitest: registerProject,
    };
  }

  // registerProject adds tc's hooks to one project and describes it for the reporter. reason
  // says why it cannot be cached, when tc could not instrument it.
  function registerProject({ project, vitest }, reason = '') {
    restrictToGivenFiles(project);
    const list = globalThis[Symbol.for('testcache.resolvedProjects')] || [];
    const config = project?.config || {};
    const viteConfig = project?.vite?.config || {};
    // Vitest 5 copies the root setupFiles into an inline project. Vitest 3 and 4 do not, so
    // a project worker would run without tc's hooks and the pair could not be cached. The
    // file is prepended here, once per project, and the transform cache is switched off
    // there too: a project can turn it back on in its own config.
    const setupFile = process.env.TESTCACHE_SETUP_FILE;
    if (setupFile && config && project !== rootProjectOf(vitest)) {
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
      envFiles: presentEnvFiles([config.root, envDirOf(project?.vite)], viteConfig.mode),
      name: projectLabel(config),
      root: typeof config.root === 'string' ? config.root : '',
      configFile: typeof viteConfig.configFile === 'string' ? viteConfig.configFile : '',
      unreadable: false,
      browser: Boolean(config.browser?.enabled),
      reason,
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
  }

  // tc-reporter.mjs calls this when the run starts, before the test files are collected. It takes
  // the projects that carry none of tc's plugins: those given as a path or glob, or declared in a
  // workspace file. On Vitest before 3.1, which has no configureVitest hook, it also does what
  // cannot wait: running only the files tc named, and leaving custom pools alone.
  function configureProjects(vitest) {
    endProjectResolution();
    const hooked = Boolean(globalThis[Symbol.for('testcache.resolvedProjects')]);
    for (const project of projectsOf(vitest)) {
      if (hasTcPlugins(project)) {
        if (hooked) continue;
        restrictToGivenFiles(project);
      } else {
        const reason = attachProjectPlugins(project, {
          analysis: analysisPlugins(),
          trackJson: createTrackJsonPlugin(),
          mainHooks,
        });
        registerProject({ project, vitest }, reason);
      }
      configurePool({ project, vitest });
    }
  }

  // A root plugin does not reach an inline project that does not extend the root, and
  // Vitest 3 and 4 do not hand it the root setupFiles either. Each inline project therefore gets
  // tc's plugins and setup file itself. A project given as a path or glob gets them from
  // testcache.configureProjects instead, once Vitest has resolved it.
  function instrumentProject(entry) {
    if (typeof entry === 'function') {
      return async (...args) => instrumentProject(await entry(...args));
    }
    if (!entry || typeof entry !== 'object' || Array.isArray(entry)) {
      return entry;
    }
    // From Vitest 5 an inline project extends the root config unless it says otherwise.
    const inheritsRoot = entry.extends === true || (vitestMajor() >= 5 && entry.extends === undefined);
    const own = Array.isArray(entry.plugins) ? entry.plugins : entry.plugins ? [entry.plugins] : [];
    mainHooks?.wrapSetupHooks(own);
    const analysis = analysisPlugins();
    const added = inheritsRoot ? [] : [analysis.early, recordResolvedProjects()];
    const last = inheritsRoot ? [] : [analysis.late, createTrackJsonPlugin(), releaseCustomPools()];
    return { ...entry, plugins: [...added, ...own, ...last] };
  }

  return { recordResolvedProjects, configureProjects, instrumentProject };
}
