import crypto from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';

function realpathSafe(p) {
  try {
    return fs.realpathSync(p);
  } catch {
    return path.resolve(p);
  }
}

function cleanModuleFile(raw) {
  if (!raw) return null;
  let p = raw;
  const qIdx = p.indexOf('?');
  if (qIdx !== -1) p = p.slice(0, qIdx);
  const hIdx = p.indexOf('#');
  if (hIdx !== -1) p = p.slice(0, hIdx);
  if (!path.isAbsolute(p)) return null;
  // A Vite virtual module ("\0virtual:x"), which Vitest 3 reports under the project root.
  if (p.includes('\0') || p.includes('__x00__')) return null;
  return moduleRealpath(p);
}

// The test files of a suite import mostly the same modules, and this process sees all of them:
// each module's symlinks are resolved once for the run, not once per test file.
const moduleRealpaths = new Map();
function moduleRealpath(p) {
  let real = moduleRealpaths.get(p);
  if (real === undefined) {
    real = realpathSafe(p);
    moduleRealpaths.set(p, real);
  }
  return real;
}

const NODE_MODULES_SEGMENT = `${path.sep}node_modules${path.sep}`;

// workerRecordedCoverage reports whether the worker that ran a test file wrote its V8 coverage
// record (coverage-setup.mjs names the file and puts hasCoverage near its start). The static
// import graph is only what tc falls back to when it did not.
function workerRecordedCoverage(projectName, testPath) {
  const covDir = process.env.TESTCACHE_COVERAGE_DIR;
  if (!covDir) return false;
  const name = crypto.createHash('sha256').update(`${projectName}\0${testPath}`).digest('hex').slice(0, 24);
  let fd;
  try {
    fd = fs.openSync(path.join(covDir, `${name}.json`), 'r');
    const head = Buffer.alloc(8192);
    const read = fs.readSync(fd, head, 0, head.length, 0);
    return head.toString('utf8', 0, read).includes('"hasCoverage":true');
  } catch {
    return false;
  } finally {
    if (fd !== undefined) fs.closeSync(fd);
  }
}

function collectTestCounts(node, counts) {
  if (!node) return;
  if (node.type === 'test') {
    counts.total += 1;
    const state = typeof node.result === 'function' ? node.result()?.state : undefined;
    if (state === 'passed') counts.passed += 1;
    else if (state === 'failed') {
      counts.failed += 1;
      const name = node.fullName || node.name;
      if (name) counts.failedTests.push(name);
    } else if (state === 'skipped') counts.skipped += 1;
    return;
  }
  if (node.children) {
    for (const child of node.children) {
      collectTestCounts(child, counts);
    }
  }
}

function collectTaskIds(node, out) {
  if (!node) return;
  if (node.id) out.add(node.id);
  if (node.children) {
    for (const child of node.children) {
      collectTaskIds(child, out);
    }
  }
}

function collectStaticImports(testModule, repoRoot, runtimeDir) {
  const graph = testModule?.viteEnvironment?.moduleGraph;
  if (!graph || typeof graph.getModuleById !== 'function') {
    return [];
  }
  const rootMod = graph.getModuleById(testModule.moduleId);
  if (!rootMod) {
    return [];
  }
  const testPath = realpathSafe(testModule.moduleId);
  const visited = new Set();
  const queue = [rootMod];
  const deps = new Set();

  for (let next = 0; next < queue.length; next++) {
    const mod = queue[next];
    if (!mod || visited.has(mod)) continue;
    visited.add(mod);
    const raw = mod.file || mod.id;
    // An installed package is never a dependency; its imports are still followed.
    const f = raw && raw.includes(NODE_MODULES_SEGMENT) ? null : cleanModuleFile(raw);
    if (
      f &&
      f !== testPath &&
      !f.includes(`${path.sep}node_modules${path.sep}`) &&
      !(runtimeDir && f.startsWith(runtimeDir + path.sep)) &&
      (f === repoRoot || f.startsWith(repoRoot + path.sep))
    ) {
      deps.add(f);
    }
    if (mod.importedModules) {
      for (const imp of mod.importedModules) {
        if (!visited.has(imp)) queue.push(imp);
      }
    }
  }
  return Array.from(deps).sort();
}

function toList(value) {
  if (Array.isArray(value)) return value;
  return value ? [value] : [];
}

const SOURCE_EXTS = ['', '.ts', '.tsx', '.js', '.jsx', '.mts', '.mjs', '.cts', '.cjs', '.json'];
const RELATIVE_IMPORT = /(?:\bfrom\s*|\bimport\s*\(?\s*|\brequire\s*\(\s*)['"](\.{1,2}\/[^'"]*)['"]/g;

function isFile(p) {
  try {
    return fs.statSync(p).isFile();
  } catch {
    return false;
  }
}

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

// graphImports follows what Vite resolved for a module, aliases included.
function graphImports(vitest, file) {
  const out = [];
  const servers = [vitest.vite, ...toList(vitest.projects).map((project) => project?.vite)];
  for (const server of servers) {
    for (const environment of Object.values(server?.environments || {})) {
      for (const mod of environment?.moduleGraph?.getModulesByFile?.(file) || []) {
        for (const imported of mod.importedModules || []) {
          if (imported.file) out.push(imported.file);
        }
      }
    }
  }
  return out;
}

// configFiles lists the project files a config names for Vitest to load in the workers
// (runner, environment, serializers...), with everything they import.
function configFiles(vitest) {
  const queue = [];
  for (const config of [vitest.config, ...toList(vitest.projects).map((project) => project?.config)]) {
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
      const found = SOURCE_EXTS.map((ext) => file + ext).find(isFile);
      if (found) queue.push(found);
    }
  }
  const seen = new Set();
  for (let next = 0; next < queue.length; next++) {
    const file = queue[next];
    if (seen.has(file) || file.includes(NODE_MODULES_SEGMENT)) continue;
    seen.add(file);
    queue.push(...relativeImports(file), ...graphImports(vitest, file));
  }
  return [...seen];
}

// Files and env vars read by the Vite main process, where the worker hooks cannot see them:
// the config's own imports, globalSetup files and what they import, and configured setupFiles.
function collectMainInputs(vitest, runtimeDir, seen) {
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
  const mainGraph = vitest.vite?.environments?.__vitest__?.moduleGraph;
  for (const mod of mainGraph?.idToModuleMap?.values() || []) {
    raw.push(mod.file || mod.id);
  }
  // Vitest 3 runs globalSetup files (and what they import) through vite-node in this process.
  // Not the ssr module graph: it also holds every module served to the workers.
  const runnerFiles = (runner) => {
    const cache = runner?.moduleCache;
    return cache && typeof cache.keys === 'function' ? Array.from(cache.keys()) : [];
  };
  raw.push(...runnerFiles(vitest.runner));
  const perProject = {};
  for (const project of toList(vitest.projects)) {
    const own = [
      ...toList(project?.config?.globalSetup),
      ...toList(project?.config?.setupFiles),
      ...runnerFiles(project?.runner),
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
  const envDir = vitest.vite?.config?.envDir;
  return {
    files: Array.from(files).sort(),
    envDir: typeof envDir === 'string' ? envDir : '',
    envKeys: configLoad.envKeys,
    perProject,
  };
}

// One cache entry stands for one (project, test file). A project tc cannot represent is
// reported with a reason and run uncached; the other projects of the same run stay cacheable.
// A reason with no project name means nothing from the run can be told apart.
// Pools whose workers are Node processes or threads. The vm and browser pools have their own
// refusal below; every other name is a custom pool, which runs without tc's hooks.
const NODE_POOLS = new Set(['', 'forks', 'threads', 'typescript']);

function projectRefusal(config) {
  if (!config) {
    return 'vitest project config could not be read';
  }
  if (config.browser?.enabled) {
    return 'vitest browser mode is not supported';
  }
  if (config.fsModuleCache === true || config.experimental?.fsModuleCache === true) {
    return 'vitest fsModuleCache is on (modules served from it are never seen by tc)';
  }
  const pool = typeof config.pool === 'string' ? config.pool : '';
  if (pool.startsWith('vm')) {
    return `vitest config uses a vm pool (${pool})`;
  }
  if (!NODE_POOLS.has(pool)) {
    return `vitest config uses a custom pool (${pool}): its workers run without tc's hooks`;
  }
  if (config.isolate === false || config.poolOptions?.[pool]?.isolate === false) {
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

function projectLabel(config) {
  const name = config?.name;
  if (typeof name === 'string') return name;
  if (name && typeof name === 'object' && typeof name.label === 'string') return name.label;
  return '';
}

// What wrapper.config.mjs recorded while Vitest resolved each project, plus the projects the
// reporter can see itself. A project whose config threw never appears in either list.
function resolvedProjectRecords(vitest) {
  const seen = globalThis[Symbol.for('testcache.resolvedProjects')];
  if (Array.isArray(seen) && seen.length > 0) return seen;
  return toList(vitest?.projects).map((project) => ({
    name: projectLabel(project?.config),
    root: typeof project?.config?.root === 'string' ? project.config.root : '',
    configFile: typeof project?.vite?.config?.configFile === 'string' ? project.vite.config.configFile : '',
    unreadable: !project?.config,
    browser: Boolean(project?.config?.browser?.enabled),
  }));
}

// dedupeProjectRecords keeps one record per name. configureVitest and the project list can
// both describe the same project, and two records of one name would look like a collision.
function dedupeProjectRecords(records) {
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

function configByProjectName(vitest) {
  const byName = new Map();
  for (const project of toList(vitest?.projects)) {
    const name = projectLabel(project?.config);
    if (name && project?.config) byName.set(name, project.config);
  }
  return byName;
}

// collectProjectReports describes every project of the run: its resolved config, hashed by
// Go into that project's cache key, and the reason it cannot be cached when there is one.
function collectProjectReports(vitest) {
  const byName = configByProjectName(vitest);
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
    const config = byName.get(record.name);
    const report = {
      name: record.name,
      root: record.root || '',
      configFile: record.configFile || '',
      browser: Boolean(record.browser),
    };
    if (record.unreadable || !config) {
      report.reason = 'vitest project config could not be read';
      return report;
    }
    if (!record.name || names.get(record.name) > 1) {
      report.reason = 'vitest project has no unique name (two unnamed projects cannot be told apart)';
      return report;
    }
    const refusal = projectRefusal(config);
    if (refusal) {
      report.reason = refusal;
      return report;
    }
    const ownSetup = process.env.TESTCACHE_SETUP_FILE || '';
    // Only fields a project sets itself. Resolved defaults (pool, maxWorkers, the full
    // include list, snapshot paths) differ between runs and between machines, and hashing
    // them would throw away a result that plain Vitest would still report.
    report.config = {
      name: record.name,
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
      define: config.defines ?? config.define ?? null,
      env: declaredEnv(config.env),
      testTimeout: config.testTimeout ?? null,
      hookTimeout: config.hookTimeout ?? null,
      globals: Boolean(config.globals),
      isolate: config.isolate !== false,
      deps: config.deps?.inline ?? null,
      pool: typeof config.pool === 'string' ? config.pool : '',
      // sequence.shuffle (and the seed with it) changes a result. The worker counts do not, so
      // they stay out of the hash.
      sequence: hashedSequence(config.sequence),
    };
    return report;
  });
}

// Reporters that only print. Any other one may write a report that a replayed file would be
// missing from.
const CONSOLE_REPORTERS = new Set(['default', 'basic', 'verbose', 'dot', 'tree', 'minimal', 'agent', 'hanging-process', 'github-actions']);

function reportWritingReporter(vitest) {
  if (process.env.TESTCACHE_PARTIAL_REPORTS === '1') return '';
  const own = process.env.TESTCACHE_REPORTER_FILE ? realpathSafe(process.env.TESTCACHE_REPORTER_FILE) : '';
  for (const entry of toList(vitest?.config?.reporters)) {
    const name = Array.isArray(entry) ? entry[0] : entry;
    if (typeof name !== 'string') return 'a custom reporter object';
    if (CONSOLE_REPORTERS.has(name) || realpathSafe(name) === own) continue;
    return `the ${name} reporter`;
  }
  return '';
}

// runRefusal is what keeps every result of a run out of the cache, whatever the projects.
function runRefusal(vitest, seen) {
  if (seen?.refusals.length > 0) return seen.refusals.join('; ');
  if (vitest?.config?.coverage?.enabled) {
    return 'coverage is enabled: a replayed file would be missing from the coverage report and its thresholds (run with --coverage=false to cache)';
  }
  const reporter = reportWritingReporter(vitest);
  if (reporter) {
    return `${reporter} is configured, and a replayed file would be missing from its report (set "partialReports" in testcache.json to accept that)`;
  }
  return '';
}

// findUncacheableConfig refuses the whole run only when no project can be told apart from
// another. One uncacheable project is reported on its own entry and the rest stay cached.
function findUncacheableConfig(vitest) {
  const declared = globalThis[Symbol.for('testcache.declaredProjects')];
  const declaredProjects = declared?.projects ?? vitest?.config?.projects;
  const declaredWorkspace = declared?.workspace ?? vitest?.config?.workspace;
  const hasDeclared =
    (Array.isArray(declaredProjects) ? declaredProjects.length > 0 : Boolean(declaredProjects)) ||
    (Array.isArray(declaredWorkspace) ? declaredWorkspace.length > 0 : Boolean(declaredWorkspace));
  const projects = collectProjectReports(vitest);
  if (hasDeclared && projects.length === 0) {
    return 'vitest config uses projects but none could be resolved';
  }
  const unnamed = projects.filter((project) => !project.name);
  if (unnamed.length > 1) {
    return 'vitest config has several unnamed projects (results cannot be told apart)';
  }
  if (!hasDeclared) {
    // No projects: the root config is the one that runs every file, and collectProjectReports
    // drops it as "the root of a projects config". Check it directly, as before projects.
    const configs = [vitest?.config, ...toList(vitest?.projects).map((project) => project?.config)];
    for (const config of configs) {
      if (!config) continue;
      const refusal = projectRefusal(config);
      if (refusal) return refusal;
    }
    return projects.map((project) => project.reason).find(Boolean) || '';
  }
  return '';
}

function readGlobalMap(name) {
  const map = globalThis[Symbol.for(name)];
  return map instanceof Map ? Object.fromEntries(map.entries()) : undefined;
}

// moduleFacts joins what the source of each module implies with what the main process read
// while loading and transforming it.
function moduleFacts(seen) {
  const facts = readGlobalMap('testcache.moduleFacts') || {};
  for (const [file, record] of seen?.modules || []) {
    facts[file] = { ...facts[file], reads: [...record.reads], lists: [...record.lists] };
  }
  return Object.keys(facts).length > 0 ? facts : undefined;
}

// unrunTests reports tests of a file that neither passed, failed nor were skipped on purpose:
// the file's pass would stand for them.
function unrunTests(testModule) {
  for (const test of testModule.children?.allTests?.() || []) {
    const result = test.result?.();
    if (!result || result.state === 'pending') return true;
    if (result.state === 'skipped' && /test run was aborted/i.test(result.note || '')) return true;
  }
  return false;
}

const INCOMPLETE_REASON = 'the run was cut short (bail or cancel) before every test of the file had run';

const MAX_ERROR_TEXT = 200;

// describeUnhandledError is the first line of an error Vitest reported outside any test.
function describeUnhandledError(err) {
  if (!err) return '';
  const name = typeof err.name === 'string' && err.name ? err.name : 'Error';
  const message = typeof err.message === 'string' ? err.message : String(err);
  const text = `${name}: ${message.split('\n')[0]}`;
  return text.length > MAX_ERROR_TEXT ? `${text.slice(0, MAX_ERROR_TEXT)}...` : text;
}

function typecheckOnly(testModule) {
  return testModule.task?.pool === 'typescript' || testModule.task?.meta?.typecheck === true;
}

export default class TestCacheReporter {
  constructor() {
    this.logsByTask = new Map();
    this.modules = [];
    this.repoRoot = realpathSafe(process.env.TESTCACHE_REPO_ROOT || process.cwd());
    this.runtimeDir = process.env.TESTCACHE_RUNTIME_DIR ? realpathSafe(process.env.TESTCACHE_RUNTIME_DIR) : '';
    this.reportFile = process.env.TESTCACHE_REPORT_FILE;
    this.typecheck = new Map();
  }

  // With bail configured and reached, a file with skipped tests may be one the bail cut short.
  markBailed() {
    const bail = this.vitest?.config?.bail || 0;
    if (bail <= 0 || this.modules.reduce((sum, mod) => sum + mod.testsFailed, 0) < bail) return;
    for (const mod of this.modules) {
      if (mod.testsSkipped > 0) mod.uncacheableReason = INCOMPLETE_REASON;
    }
  }

  onInit(vitest) {
    this.vitest = vitest;
    globalThis[Symbol.for('testcache.configureProjects')]?.(vitest);
  }

  onUserConsoleLog(log) {
    if (!log || !log.taskId || !log.content) return;
    const list = this.logsByTask.get(log.taskId) || [];
    list.push({ type: log.type || 'stdout', content: log.content });
    this.logsByTask.set(log.taskId, list);
  }

  onTestModuleEnd(testModule) {
    const filePath = realpathSafe(testModule.moduleId);
    const projectName = typeof testModule.project?.name === 'string' ? testModule.project.name : '';
    const state = typeof testModule.state === 'function' ? testModule.state() : 'unknown';
    const diag = typeof testModule.diagnostic === 'function' ? testModule.diagnostic() : { duration: 0 };
    const counts = { total: 0, passed: 0, failed: 0, skipped: 0, failedTests: [] };
    collectTestCounts(testModule, counts);

    const taskIds = new Set();
    collectTaskIds(testModule, taskIds);
    const logs = [];
    for (const id of taskIds) {
      const entries = this.logsByTask.get(id);
      if (entries) {
        for (const item of entries) logs.push(item.content);
      }
    }

    // Walking the import graph of every test file in this process, which also serves the
    // workers' transforms, was the largest cost tc added to a run. It is only needed for a
    // passing file whose worker could not record coverage.
    const needsGraph = state === 'passed' && !workerRecordedCoverage(projectName, filePath);
    const staticImports = needsGraph ? collectStaticImports(testModule, this.repoRoot, this.runtimeDir) : [];
    this.modules.push({
      testPath: filePath,
      projectName,
      relativeId: testModule.relativeModuleId || path.basename(filePath),
      passed: state === 'passed',
      state,
      durationMs: Math.round(diag?.duration || 0),
      testsTotal: counts.total,
      testsPassed: counts.passed,
      testsFailed: counts.failed,
      testsSkipped: counts.skipped,
      failedTests: counts.failedTests,
      logs,
      staticImports,
      ...(unrunTests(testModule) ? { uncacheableReason: INCOMPLETE_REASON } : {}),
      // A *.test-d.ts file is never executed: tsc checks it, and tc keys it on tsc's build info.
      ...(typecheckOnly(testModule) ? { typecheck: true } : {}),
    });
    if (typecheckOnly(testModule)) {
      this.recordTypecheck(testModule.project);
    }
  }

  // recordTypecheck keeps how Vitest ran tsc for a project whose type tests ran: tc needs it
  // to find tsc's build info and to know what a type test's result depends on.
  recordTypecheck(project) {
    const name = typeof project?.name === 'string' ? project.name : '';
    if (this.typecheck.has(name)) return;
    const config = project?.config || {};
    const typecheck = config.typecheck || {};
    const root = realpathSafe(config.root || process.cwd());
    this.typecheck.set(name, {
      projectName: name,
      root,
      checker: typeof typecheck.checker === 'string' ? typecheck.checker : 'custom',
      build: typecheck.build === true,
      ignoreSourceErrors: typecheck.ignoreSourceErrors === true,
      ...(typecheck.tsconfig ? { tsconfig: realpathSafe(path.resolve(root, typecheck.tsconfig)) } : {}),
      ...(process.versions.pnp ? { pnp: true } : {}),
    });
  }

  onTestRunEnd(testModules, unhandledErrors) {
    if (!this.reportFile) return;
    const ignored = this.vitest?.config?.dangerouslyIgnoreUnhandledErrors;
    const errors = Array.isArray(unhandledErrors) && !ignored ? unhandledErrors : [];
    const seen = globalThis[Symbol.for('testcache.mainCollect')]?.(this.vitest);
    this.markBailed();
    fs.mkdirSync(path.dirname(this.reportFile), { recursive: true });
    const tmp = `${this.reportFile}.${process.pid}.tmp`;
    fs.writeFileSync(
      tmp,
      JSON.stringify({
        modules: this.modules,
        projects: collectProjectReports(this.vitest),
        importGlobs: readGlobalMap('testcache.importGlobs'),
        moduleFacts: moduleFacts(seen),
        mainInputs: collectMainInputs(this.vitest, this.runtimeDir, seen),
        uncacheableReason: runRefusal(this.vitest, seen) || findUncacheableConfig(this.vitest),
        nodeVersion: process.version,
        present: seen?.present || [],
        ...(this.typecheck.size > 0 ? { typecheck: [...this.typecheck.values()] } : {}),
        ...(errors.length > 0
          ? { unhandledErrors: errors.length, firstUnhandledError: describeUnhandledError(errors[0]) }
          : {}),
      }),
    );
    fs.renameSync(tmp, this.reportFile);
  }
}
