import fs from 'node:fs';
import { createRequire } from 'node:module';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const CONFIG_LOAD_KEY = Symbol.for('testcache.configLoad');
const PARENT_POLL_MS = 250;

const projectRoot = process.env.TESTCACHE_PROJECT_ROOT || process.cwd();

const vitestConfigPath = process.env.TESTCACHE_VITEST_CONFIG_ENTRY;
const vitestConfigEntry = vitestConfigPath ? pathToFileURL(vitestConfigPath).href : 'vitest/config';

const ownDir = path.dirname(fileURLToPath(import.meta.url));
const ownRequire = createRequire(import.meta.url);
const load = (name) => import(/* @vite-ignore */ pathToFileURL(path.join(ownDir, name)).href);
const { errorText, reportTcEvent } = await load('main-util.mjs');
const { hasParser, markRunMissing, moduleGraphs } = await load('vitest-main.mjs');
const { recordEnvKey, recordEnvReads, redirectConfigViteImport, usedEnvKeys } = await load('config-env.mjs');
const { createTrackJsonPlugin } = await load('config-track-json.mjs');
const { releaseCustomPools, vitestMajor } = await load('config-pools.mjs');
const { disableModuleCache, projectInstrumentation } = await load('config-projects.mjs');
const { createAnalysisPlugins } = await load('analysis.mjs');

let viteEntry = process.env.TESTCACHE_VITE_ENTRY
  ? pathToFileURL(process.env.TESTCACHE_VITE_ENTRY).href
  : '';
if (!viteEntry) {
  try {
    const req = createRequire(vitestConfigPath || `${projectRoot}/package.json`);
    viteEntry = pathToFileURL(req.resolve('vite')).href;
  } catch (err) {
    viteEntry = 'vite';
    reportTcEvent('js.config', 'info', 'vite_unresolved', 'vite could not be resolved from the project; importing it by name', {
      from: vitestConfigPath || projectRoot,
      error: errorText(err),
    });
  }
}

const viteMod = await import(/* @vite-ignore */ viteEntry);
const { loadConfigFromFile } = viteMod;
const { defineConfig } = await import(/* @vite-ignore */ vitestConfigEntry);

if (!hasParser(viteMod)) markRunMissing('vite-parser');

// Only the run observes the main process: discovery reads the same config.
const mainHooks = process.env.TESTCACHE_REPORT_FILE ? ownRequire(path.join(ownDir, 'main-hooks.cjs')) : null;
mainHooks?.install({
  repoRoot: process.env.TESTCACHE_REPO_ROOT || projectRoot,
  runtimeDir: process.env.TESTCACHE_RUNTIME_DIR,
});
globalThis[Symbol.for('testcache.mainCollect')] = (vitest) => mainHooks?.collect(moduleGraphs(vitest));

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
const redirectViteImport = () => redirectConfigViteImport(viteEntry, 'default' in viteMod);
const restoreViteImport = redirectViteImport();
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
    return usedEnvKeys();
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

// Vitest loads the config of a project given as a path, or extended from a file, after this
// one. Until the run starts, its loadEnv calls and what its plugins read are recorded too.
function watchProjectResolution() {
  if (!baseTest.projects && !baseTest.workspace) return;
  const pending = (globalThis[Symbol.for('testcache.endResolution')] ||= []);
  pending.push(redirectViteImport());
  mainHooks?.watchProjectResolution(true);
}

function endProjectResolution() {
  for (const restore of globalThis[Symbol.for('testcache.endResolution')]?.splice(0) || []) restore();
  mainHooks?.watchProjectResolution(false);
}

const WORKSPACE_NAMES = ['vitest.workspace', 'vitest.projects'];
const WORKSPACE_EXTENSIONS = ['.ts', '.mts', '.cts', '.js', '.mjs', '.cjs', '.json'];

// Vitest 3 looks for a workspace file beside its config file. Here that is this file, so the
// one beside the project's own config is named explicitly.
function nameDiscoveredWorkspace() {
  if (vitestMajor() !== 3 || baseTest.projects || baseTest.workspace !== undefined) return;
  const dir = loaded?.path ? path.dirname(loaded.path) : path.resolve(projectRoot, base.root || '.');
  const present = new Set(fs.readdirSync(dir));
  const found = WORKSPACE_NAMES.flatMap((name) => WORKSPACE_EXTENSIONS.map((ext) => name + ext)).find((name) => present.has(name));
  if (found) baseTest.workspace = path.join(dir, found);
}
nameDiscoveredWorkspace();

const { recordResolvedProjects, configureProjects, instrumentProject } = projectInstrumentation({
  mainHooks,
  projectRoot,
  viteMod,
  endProjectResolution,
});
globalThis[Symbol.for('testcache.configureProjects')] = configureProjects;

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
const rootPlugins = mainHooks ? mainHooks.wrapSetupHooks(existingPlugins) : existingPlugins;

watchProjectResolution();

export default defineConfig({
  ...base,
  plugins: [analysis.early, recordResolvedProjects(), ...rootPlugins, analysis.late, createTrackJsonPlugin(), releaseCustomPools()],
  test: baseTest,
});
