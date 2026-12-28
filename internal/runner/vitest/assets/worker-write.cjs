// Writes the record of one test file into TESTCACHE_COVERAGE_DIR.
const crypto = require('node:crypto');
const path = require('node:path');
const adapter = require('./vitest-worker.cjs');
const { PHASE_LATE, state, coverageDir, reportTcEvent, errorText } = require('./worker-state.cjs');

function recordJSON(active) {
  const sorted = (set) => Array.from(set).filter((p) => p !== active.testPath).sort();
  const jsonReads = Object.fromEntries([...active.jsonReads].map(([file, reads]) => [file, [...reads]]));
  // The order matters: the reporter looks for hasCoverage near the start of the file.
  return JSON.stringify({
    testPath: active.testPath,
    hasCoverage: active.hasCoverage,
    executedFiles: sorted(active.assumeExecuted ? new Set([...active.executed, ...active.loaded]) : active.executed),
    loadedFiles: sorted(active.loaded),
    fsReads: sorted(active.paths.read),
    fsExists: sorted(active.paths.exists),
    fsModes: sorted(active.paths.mode),
    fsLists: sorted(active.paths.list),
    fsTrees: sorted(active.paths.tree),
    fsLinks: sorted(active.paths.link),
    fsPresent: sorted(active.present),
    envReads: Array.from(active.envKeys).sort(),
    ...(Object.keys(jsonReads).length > 0 ? { jsonReads } : {}),
    ...(active.uncacheableReasons.length > 0 ? { uncacheableReason: active.uncacheableReasons.join('; ') } : {}),
  });
}

function writeRecord(active) {
  if (!coverageDir || !active.testPath) {
    return;
  }
  // One file can run in several projects, each with its own reads. The project name keeps
  // those records apart; a run with no projects hashes the path alone, as before.
  const projectName = adapter.projectName();
  const hash = crypto.createHash('sha256').update(`${projectName}\0${active.testPath}`).digest('hex').slice(0, 24);
  const outPath = path.join(coverageDir, `${hash}.json`);
  const tmpPath = `${outPath}.${process.pid}.tmp`;
  // A full, read-only or deleted cache must not fail the test: without a record tc does not
  // cache its pass.
  try {
    state.origFs.mkdirSync(coverageDir, { recursive: true });
    state.origFs.writeFileSync(tmpPath, recordJSON(active));
    state.origFs.renameSync(tmpPath, outPath);
  } catch (err) {
    // An earlier, shorter record of this file must not stand for the whole of it.
    removeQuietly(tmpPath);
    removeQuietly(outPath);
    reportTcEvent('warn', 'cache_write_failed', 'could not write the record of a test file; its pass is not cached', {
      error: errorText(err),
    });
  }
  active.written = true;
}

function removeQuietly(file) {
  try {
    state.origFs.unlinkSync(file);
  } catch {
    // Not there, or the cache cannot be written at all: then nor can the report.
  }
}

// writeLate rewrites the record when something arrives after it was first written: a cleanup
// returned by beforeAll, the code after aroundAll, a timer.
function writeLate() {
  if (state.phase === PHASE_LATE && state.active?.written) {
    writeRecord(state.active);
  }
}

module.exports = { writeRecord, writeLate };
