// What the run reports of each test file.
import crypto from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { NODE_MODULES_SEGMENT, cleanModuleFile, realpathSafe } from './main-util.mjs';

// workerRecordedCoverage reports whether the worker that ran a test file wrote its V8 coverage
// record (coverage-setup.mjs names the file and puts hasCoverage near its start). The static
// import graph is only what tc falls back to when it did not.
export function workerRecordedCoverage(projectName, testPath) {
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

export function collectTestCounts(node, counts) {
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

export function collectTaskIds(node, out) {
  if (!node) return;
  if (node.id) out.add(node.id);
  if (node.children) {
    for (const child of node.children) {
      collectTaskIds(child, out);
    }
  }
}

export function collectStaticImports(graph, testModule, repoRoot, runtimeDir) {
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

// unrunTests reports tests of a file that neither passed, failed nor were skipped on purpose:
// the file's pass would stand for them.
export function unrunTests(testModule) {
  for (const test of testModule.children?.allTests?.() || []) {
    const result = test.result?.();
    if (!result || result.state === 'pending') return true;
    if (result.state === 'skipped' && /test run was aborted/i.test(result.note || '')) return true;
  }
  return false;
}

export const INCOMPLETE_REASON = 'the run was cut short (bail or cancel) before every test of the file had run';

const MAX_ERROR_TEXT = 200;

// describeUnhandledError is the first line of an error Vitest reported outside any test.
export function describeUnhandledError(err) {
  if (!err) return '';
  const name = typeof err.name === 'string' && err.name ? err.name : 'Error';
  const message = typeof err.message === 'string' ? err.message : String(err);
  const text = `${name}: ${message.split('\n')[0]}`;
  return text.length > MAX_ERROR_TEXT ? `${text.slice(0, MAX_ERROR_TEXT)}...` : text;
}
