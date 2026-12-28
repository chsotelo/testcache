// Helpers of the files tc loads into Vitest's main process.
import fs from 'node:fs';
import { createRequire } from 'node:module';
import path from 'node:path';

const { stripQueryAndHash } = createRequire(import.meta.url)('./hooks-common.cjs');

export function realpathSafe(p) {
  try {
    return fs.realpathSync(p);
  } catch {
    return path.resolve(p);
  }
}

export function errorText(err) {
  return String(err?.message || err);
}

// Reports a problem to tc's run log: one JSON line in the file tc reads when Vitest exits.
export function reportTcEvent(component, level, code, msg, attrs) {
  const file = process.env.TESTCACHE_EVENTS_FILE;
  if (!file) return;
  try {
    fs.appendFileSync(file, `${JSON.stringify({ level, component, code, msg, attrs })}\n`);
  } catch {
    // The run log is best effort: the run never fails because of it.
  }
}

export function toList(value) {
  if (Array.isArray(value)) return value;
  return value ? [value] : [];
}

export function cleanModuleFile(raw) {
  if (!raw) return null;
  const p = stripQueryAndHash(raw);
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

export const NODE_MODULES_SEGMENT = `${path.sep}node_modules${path.sep}`;

export const SOURCE_EXTS = ['', '.ts', '.tsx', '.js', '.jsx', '.mts', '.mjs', '.cts', '.cjs', '.json'];

export function isFile(p) {
  try {
    return fs.statSync(p).isFile();
  } catch {
    return false;
  }
}

export function projectLabel(config) {
  const name = config?.name;
  if (typeof name === 'string') return name;
  if (name && typeof name === 'object' && typeof name.label === 'string') return name.label;
  return '';
}

// The directory Vite loads .env files from, or "" when it loads none (envDir: false).
export function envDirOf(server) {
  const envDir = server?.config?.envDir;
  return typeof envDir === 'string' ? envDir : '';
}
