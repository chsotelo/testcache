// Describes every Vitest project of the run: what its config is, for its cache key, and why it
// cannot be cached when there is one.
import { envDirOf, projectLabel, toList } from './main-util.mjs';
import { checkProject, definesOf, inlinedDepsOf, moduleCacheOn, poolIsolates, projectsOf } from './vitest-main.mjs';

// One cache entry stands for one (project, test file). A project tc cannot represent is
// reported with a reason and run uncached; the other projects of the same run stay cacheable.
// A reason with no project name means nothing from the run can be told apart.
// Pools whose workers are Node processes or threads. The vm and browser pools have their own
// refusal below; every other name is a custom pool, which runs without tc's hooks.
const NODE_POOLS = new Set(['', 'forks', 'threads', 'typescript']);

export function projectRefusal(config) {
  if (!config) {
    return 'vitest project config could not be read';
  }
  if (config.browser?.enabled) {
    return 'vitest browser mode is not supported';
  }
  if (moduleCacheOn(config)) {
    return 'vitest fsModuleCache is on (modules served from it are never seen by tc)';
  }
  const pool = typeof config.pool === 'string' ? config.pool : '';
  if (pool.startsWith('vm')) {
    return `vitest config uses a vm pool (${pool})`;
  }
  if (!NODE_POOLS.has(pool)) {
    return `vitest config uses a custom pool (${pool}): its workers run without tc's hooks`;
  }
  if (!poolIsolates(config, pool)) {
    return 'vitest config disables isolation (isolate: false)';
  }
  const shuffle = config.sequence?.shuffle;
  if (shuffle === true || shuffle?.files || shuffle?.tests) {
    return 'vitest config shuffles the test order (sequence.shuffle)';
  }
  return '';
}

function relativeToRoot(root, file) {
  const text = String(file);
  if (!root || !text.startsWith(root)) return text;
  return text.slice(root.length).replace(/^[/\\]/, '');
}

// The seed only orders tests when the project shuffles, and a project that shuffles is never
// cached. Vitest 5 gives every project a fresh seed on each run as soon as one project
// shuffles: hashing it made every other project of that suite miss on every run.
function hashedSequence(sequence) {
  if (!sequence || typeof sequence !== 'object') return null;
  return {
    sequencer: sequence.sequencer ?? null,
    shuffle: sequence.shuffle ?? null,
    seed: sequence.shuffle ? (sequence.seed ?? null) : null,
    hooks: sequence.hooks ?? null,
    setupFiles: sequence.setupFiles ?? null,
  };
}

// declaredEnv keeps the test.env entries the config sets itself. A config that spreads the
// process environment into test.env (`env: loadEnv('', cwd, '')`) also copies every variable
// tc sets for this one run, such as the path of its per-run setup file, and the hash would
// change on every run. A variable that equals the process's own value is inherited, not
// declared: tc already tracks it as an env input of the config load and of each test file.
function declaredEnv(env) {
  if (!env || typeof env !== 'object') return null;
  const out = {};
  for (const key of Object.keys(env).sort()) {
    if (process.env[key] !== undefined && String(env[key]) === process.env[key]) continue;
    out[key] = env[key];
  }
  return out;
}

// hashedConfig is what of a project's config goes into its cache key.
export function hashedConfig(name, config) {
  const ownSetup = process.env.TESTCACHE_SETUP_FILE || '';
  // Only fields a project sets itself. Resolved defaults (pool, maxWorkers, the full
  // include list, snapshot paths) differ between runs and between machines, and hashing
  // them would throw away a result that plain Vitest would still report.
  return {
    name,
    // root and dir are absolute and differ per checkout. The files they point at are hashed
    // on their own, so the key keeps only whether the project set them.
    root: config.root ? 'set' : '',
    dir: config.dir ? 'set' : '',
    environment: config.environment || '',
    // tc prepends its own setup file so the hooks load. It is not part of the project's config.
    // Paths are relative to the project root: the absolute form differs per checkout.
    setupFiles: toList(config.setupFiles).map((file) => relativeToRoot(config.root, file)).filter((file) => file && file !== ownSetup).sort(),
    globalSetup: toList(config.globalSetup).map((file) => relativeToRoot(config.root, file)).filter(Boolean).sort(),
    include: toList(config.include).map(String).sort(),
    exclude: toList(config.exclude).map(String).sort(),
    includeSource: toList(config.includeSource).map(String).sort(),
    alias: config.alias ?? null,
    define: definesOf(config),
    env: declaredEnv(config.env),
    testTimeout: config.testTimeout ?? null,
    hookTimeout: config.hookTimeout ?? null,
    globals: Boolean(config.globals),
    isolate: config.isolate !== false,
    deps: inlinedDepsOf(config),
    pool: typeof config.pool === 'string' ? config.pool : '',
    // sequence.shuffle (and the seed with it) changes a result. The worker counts do not, so
    // they stay out of the hash.
    sequence: hashedSequence(config.sequence),
  };
}

// What wrapper.config.mjs recorded while Vitest resolved each project, plus the projects the
// reporter can see itself. A project whose config threw never appears in either list.
export function resolvedProjectRecords(vitest) {
  const seen = globalThis[Symbol.for('testcache.resolvedProjects')];
  if (Array.isArray(seen) && seen.length > 0) return seen;
  return projectsOf(vitest).map((project) => ({
    name: projectLabel(project?.config),
    root: typeof project?.config?.root === 'string' ? project.config.root : '',
    configFile: typeof project?.vite?.config?.configFile === 'string' ? project.vite.config.configFile : '',
    unreadable: !project?.config,
    browser: Boolean(project?.config?.browser?.enabled),
  }));
}

// dedupeProjectRecords keeps one record per name. configureVitest and the project list can
// both describe the same project, and two records of one name would look like a collision.
export function dedupeProjectRecords(records) {
  const seen = new Set();
  const out = [];
  for (const record of records) {
    const key = record.name || '';
    if (key && seen.has(key)) continue;
    if (key) seen.add(key);
    out.push(record);
  }
  return out;
}

function projectsByName(vitest) {
  const byName = new Map();
  for (const project of projectsOf(vitest)) {
    const name = projectLabel(project?.config);
    if (name && project?.config) byName.set(name, project);
  }
  return byName;
}

// collectProjectReports describes every project of the run: its resolved config, hashed by
// Go into that project's cache key, and the reason it cannot be cached when there is one.
export function collectProjectReports(vitest) {
  const byName = projectsByName(vitest);
  const records = dedupeProjectRecords(resolvedProjectRecords(vitest));
  const names = new Map();
  for (const record of records) {
    names.set(record.name, (names.get(record.name) || 0) + 1);
  }
  const unnamed = records.filter((record) => !record.name).length;
  // The root project of a config that only declares projects runs no file. It is the one
  // unnamed record when every declared project has a name; two unnamed records are projects
  // tc cannot tell apart, and those stay in the report.
  const dropRoot = unnamed === 1;
  return records.filter((record) => record.name || !dropRoot).map((record) => {
    const project = byName.get(record.name);
    const config = project?.config;
    const report = {
      name: record.name,
      root: record.root || '',
      envDir: envDirOf(project?.vite),
      configFile: record.configFile || '',
      browser: Boolean(record.browser),
      envFiles: record.envFiles || [],
    };
    if (record.unreadable || !config) {
      report.reason = 'vitest project config could not be read';
      return report;
    }
    if (!record.name || names.get(record.name) > 1) {
      report.reason = 'vitest project has no unique name (two unnamed projects cannot be told apart)';
      return report;
    }
    const refusal = record.reason || checkProject(project) || projectRefusal(config);
    if (refusal) {
      report.reason = refusal;
      return report;
    }
    report.config = hashedConfig(record.name, config);
    return report;
  });
}
