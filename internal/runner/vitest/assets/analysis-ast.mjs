// Parsing modules with Vite's parsers, walking the tree and the paths the facts are kept under.
import fs from 'node:fs';
import { createRequire } from 'node:module';
import path from 'node:path';

export const JS_TS_EXTS = new Set(['.js', '.jsx', '.mjs', '.cjs', '.ts', '.tsx', '.mts', '.cts']);

let viteParsers = {};

export function useParsers(vite) {
  viteParsers = vite;
}

const common = createRequire(import.meta.url)('./hooks-common.cjs');

export const { stripQueryAndHash } = common;

export const resolveWithMissingAncestor = (absPath) => common.resolveWithMissingAncestor(absPath, fs.realpathSync);

export function toPosix(p) {
  return p.split(path.sep).join('/');
}

export async function parseSourceProgram(cleanId, code) {
  if (typeof viteParsers.parseSync === 'function') {
    const ext = path.extname(cleanId).toLowerCase();
    const opts = JS_TS_EXTS.has(ext) ? undefined : { lang: 'tsx' };
    const parsed = viteParsers.parseSync(cleanId, code, opts);
    if (parsed?.program && (!parsed.errors || parsed.errors.length === 0 || parsed.program.body?.length > 0)) {
      return parsed.program;
    }
  }
  if (typeof viteParsers.parseAstAsync === 'function') {
    try {
      return await viteParsers.parseAstAsync(code);
    } catch {
      // Vite 7 and older (Vitest 3) parse with Rollup, which reads JavaScript only: strip the
      // TypeScript and JSX first. Bare imports, vi.mock calls and import.meta.glob survive it.
      return parseStripped(cleanId, code);
    }
  }
  return null;
}

export async function parseStripped(cleanId, code) {
  if (typeof viteParsers.transformWithEsbuild !== 'function') {
    return null;
  }
  try {
    const stripped = await viteParsers.transformWithEsbuild(code, cleanId, { sourcemap: false });
    return await viteParsers.parseAstAsync(stripped.code);
  } catch {
    return null;
  }
}

export function walkAst(node, onNode) {
  if (!node || typeof node !== 'object') return;
  if (Array.isArray(node)) {
    for (const item of node) walkAst(item, onNode);
    return;
  }
  if (typeof node.type === 'string') {
    onNode(node);
  }
  for (const key of Object.keys(node)) {
    if (key === 'loc' || key === 'start' || key === 'end' || key === 'span') continue;
    const child = node[key];
    if (child && typeof child === 'object') {
      walkAst(child, onNode);
    }
  }
}

export function extractStringLiteral(node) {
  if (!node) return null;
  if (node.type === 'Literal' && typeof node.value === 'string') {
    return node.value;
  }
  if (node.type === 'TemplateLiteral' && node.expressions?.length === 0 && node.quasis?.length === 1) {
    return node.quasis[0].value.cooked ?? node.quasis[0].value.raw ?? null;
  }
  return null;
}
