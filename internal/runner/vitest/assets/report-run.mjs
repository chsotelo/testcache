// What concerns the whole run: why nothing of it may be cached, and the facts about modules.
import { realpathSafe, toList } from './main-util.mjs';
import { collectProjectReports, projectRefusal } from './report-projects.mjs';
import { checkProject, checkRun, projectsOf } from './vitest-main.mjs';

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
export function runRefusal(vitest, seen) {
  if (seen?.refusals.length > 0) return seen.refusals.join('; ');
  const missing = checkRun(vitest);
  if (missing) return missing;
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
export function findUncacheableConfig(vitest) {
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
    const configs = [vitest?.config, ...projectsOf(vitest).map((project) => project?.config)];
    for (const config of configs) {
      if (!config) continue;
      const refusal = projectRefusal(config);
      if (refusal) return refusal;
    }
    const missing = projectsOf(vitest).map(checkProject).find(Boolean);
    if (missing) return missing;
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
export function moduleFacts(seen) {
  const facts = readGlobalMap('testcache.moduleFacts') || {};
  for (const [file, record] of seen?.modules || []) {
    facts[file] = { ...facts[file], reads: [...record.reads], lists: [...record.lists] };
  }
  return Object.keys(facts).length > 0 ? facts : undefined;
}

export { readGlobalMap };
