// The reporter tc adds to a run: it writes what Vitest ran into TESTCACHE_REPORT_FILE.
import fs from 'node:fs';
import path from 'node:path';
import { realpathSafe, reportTcEvent, errorText } from './main-util.mjs';
import {
  INCOMPLETE_REASON,
  collectStaticImports,
  collectTaskIds,
  collectTestCounts,
  describeUnhandledError,
  unrunTests,
  workerRecordedCoverage,
} from './report-modules.mjs';
import { collectMainInputs } from './report-main-inputs.mjs';
import { collectProjectReports } from './report-projects.mjs';
import { findUncacheableConfig, moduleFacts, readGlobalMap, runRefusal } from './report-run.mjs';
import { isTypecheckModule, missingCapability, staticImportGraph } from './vitest-main.mjs';

// What one test file may print and still be cached. A replay prints it all again, so a
// longer output is not stored cut short: the file just runs every time.
const MAX_REPLAYED_OUTPUT = 1 << 20;

function reportWriteFailure(err) {
  reportTcEvent('js.reporter', 'warn', 'cache_write_failed', 'could not write the run report; nothing from this run is cached', {
    error: errorText(err),
  });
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
    const list = this.logsByTask.get(log.taskId) || { contents: [], size: 0 };
    // Past the limit only the size matters: it already says the file is not cached.
    if (list.size <= MAX_REPLAYED_OUTPUT) list.contents.push(log.content);
    list.size += log.content.length;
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
    const printed = Array.from(taskIds, (id) => this.logsByTask.get(id)).filter(Boolean);
    const overLimit = printed.reduce((sum, list) => sum + list.size, 0) > MAX_REPLAYED_OUTPUT;
    const logs = overLimit ? [] : printed.flatMap((list) => list.contents);

    // Walking the import graph of every test file in this process, which also serves the
    // workers' transforms, was the largest cost tc added to a run. It is only needed for a
    // passing file whose worker could not record coverage.
    const typecheck = isTypecheckModule(testModule);
    const needsGraph = state === 'passed' && !workerRecordedCoverage(projectName, filePath);
    const graph = needsGraph ? staticImportGraph(testModule) : null;
    const staticImports = graph ? collectStaticImports(graph, testModule, this.repoRoot, this.runtimeDir) : [];
    // With neither coverage nor a graph nothing says what the file imported.
    const blind = needsGraph && !graph && !typecheck;
    this.modules.push({
      testPath: filePath,
      projectName,
      relativeId: testModule.relativeModuleId || path.basename(filePath),
      passed: state === 'passed',
      state,
      durationMs: Math.round(diag?.duration || 0),
      workerMs: Math.round((diag?.environmentSetupDuration || 0) + (diag?.prepareDuration || 0) + (diag?.collectDuration || 0)
        + (diag?.setupDuration || 0) + (diag?.duration || 0)),
      workers: Number(this.vitest?.config?.maxWorkers) || 0,
      testsTotal: counts.total,
      testsPassed: counts.passed,
      testsFailed: counts.failed,
      testsSkipped: counts.skipped,
      failedTests: counts.failedTests,
      logs,
      staticImports,
      ...(overLimit ? { uncacheableReason: 'printed more than 1 MiB of console output, which tc does not replay' } : {}),
      ...(blind ? { uncacheableReason: missingCapability('static-import-graph') } : {}),
      ...(unrunTests(testModule) ? { uncacheableReason: INCOMPLETE_REASON } : {}),
      // A *.test-d.ts file is never executed: tsc checks it, and tc keys it on tsc's build info.
      ...(typecheck ? { typecheck: true } : {}),
    });
    if (typecheck) {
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

  // A full, read-only or deleted cache must not fail the run: without a report tc stores
  // nothing from it.
  onTestRunEnd(testModules, unhandledErrors) {
    try {
      this.writeReport(testModules, unhandledErrors);
    } catch (err) {
      reportWriteFailure(err);
    }
  }

  writeReport(testModules, unhandledErrors) {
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
