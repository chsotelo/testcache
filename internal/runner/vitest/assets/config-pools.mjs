// Which workers of a project get tc's hooks, and how early.
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { addWorkerArgs, codeBeforeSetup, parseVersion } from './vitest-main.mjs';

const ownDir = path.dirname(fileURLToPath(import.meta.url));

export const vitestMajor = () => parseVersion(process.env.TESTCACHE_VITEST_VERSION).major;

// The pools that run a test file in Node, or that tc refuses by name. Any other pool is a
// custom one: its workers may be another runtime (an edge or worker runtime, a sandbox) where
// Node's hooks do not exist.
const KNOWN_POOLS = new Set(['forks', 'threads', 'vmForks', 'vmThreads', 'browser', 'typescript']);

// tc's setup file is taken out of every project that ends up on a custom pool, and out of
// every project of a run that measures coverage, so its tests run exactly as they do without
// tc (tc's own V8 session would change what the coverage provider sees). They are never cached
// (tc-reporter.mjs says why). A plugin may choose the pool in its own configureVitest, as some
// runtime plugins do, so this one has to run after all the others.
export function releaseCustomPools() {
  return { name: 'testcache:custom-pools', enforce: 'post', configureVitest: configurePool };
}

export function configurePool({ project, vitest }) {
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
  // Only then are the hooks preloaded: installing them before Vitest itself starts costs tens
  // of milliseconds for every test file.
  if (!codeBeforeSetup(config)) return;
  preloadWorkers(config);
  // Vitest 3 creates its pools from the root config and ignores a project's execArgv.
  if (vitestMajor() < 4 && vitest?.config) preloadWorkers(vitest.config);
}

// preloadWorkers adds tc's preload to the arguments of a config's workers.
function preloadWorkers(config) {
  const preload = ['--require', path.join(ownDir, 'tc-preload.cjs')];
  addWorkerArgs(config, preload, vitestMajor());
}
