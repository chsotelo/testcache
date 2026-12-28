// What the import.meta.glob calls of a module match.
import path from 'node:path';
import { extractStringLiteral, resolveWithMissingAncestor, toPosix, walkAst } from './analysis-ast.mjs';
import { globResolveOptions } from './vitest-main.mjs';

const INVALID_AST_VAL = Symbol('invalid');

function isImportMetaGlobCallee(callee) {
  if (!callee || callee.type !== 'MemberExpression' || callee.computed) {
    return false;
  }
  const obj = callee.object;
  const prop = callee.property;
  return (
    obj?.type === 'MetaProperty' &&
    obj.meta?.name === 'import' &&
    obj.property?.name === 'meta' &&
    prop?.type === 'Identifier' &&
    prop.name === 'glob'
  );
}

// TypeScript that leaves a literal as it is: `{ ... } as const`, `satisfies`, parentheses.
const TRANSPARENT = new Set(['TSAsExpression', 'TSSatisfiesExpression', 'TSNonNullExpression', 'ParenthesizedExpression']);

const unwrap = (node) => (TRANSPARENT.has(node?.type) ? unwrap(node.expression) : node);

function extractRawGlobs(node) {
  const argNode = unwrap(node);
  if (!argNode) return null;
  if (argNode.type === 'ArrayExpression') {
    const out = [];
    for (const el of argNode.elements || []) {
      if (!el) continue;
      const s = extractStringLiteral(unwrap(el));
      if (s === null) return null;
      out.push(s);
    }
    return out;
  }
  const single = extractStringLiteral(argNode);
  return single === null ? null : [single];
}

function evalStaticAstNode(wrapped) {
  const node = unwrap(wrapped);
  if (!node) return INVALID_AST_VAL;
  if (node.type === 'Literal') return node.value;
  if (node.type === 'Identifier' && node.name === 'undefined') return undefined;
  if (node.type === 'TemplateLiteral' && node.expressions?.length === 0 && node.quasis?.length === 1) {
    return node.quasis[0].value.cooked ?? node.quasis[0].value.raw;
  }
  if (node.type === 'UnaryExpression' && node.argument?.type === 'Literal') {
    if (node.operator === '!') return !node.argument.value;
    if (node.operator === '-') return -node.argument.value;
    if (node.operator === '+') return +node.argument.value;
  }
  if (node.type === 'ObjectExpression') {
    const obj = {};
    for (const prop of node.properties || []) {
      if (prop.type !== 'Property' || prop.computed || prop.kind !== 'init') {
        return INVALID_AST_VAL;
      }
      const key =
        prop.key?.type === 'Identifier'
          ? prop.key.name
          : prop.key?.type === 'Literal'
            ? String(prop.key.value)
            : null;
      if (key === null) return INVALID_AST_VAL;
      const val = evalStaticAstNode(prop.value);
      if (val === INVALID_AST_VAL) return INVALID_AST_VAL;
      obj[key] = val;
    }
    return obj;
  }
  return INVALID_AST_VAL;
}

// collectGlobCalls lists the import.meta.glob calls of a module, with null for one whose
// arguments cannot be read without running code.
export function collectGlobCalls(program) {
  const calls = [];
  walkAst(program, (node) => {
    if (node.type !== 'CallExpression' || !isImportMetaGlobCallee(node.callee)) {
      return;
    }
    const [pattern, settings] = node.arguments || [];
    const globs = extractRawGlobs(pattern);
    const options = settings ? evalStaticAstNode(settings) : {};
    const readable = globs && options && typeof options === 'object';
    calls.push(readable ? { globs, options } : null);
  });
  return calls;
}

// Where the pattern part of a glob starts: wildcards, classes, braces and the groups of
// extglob. A directory merely named "(group)" stays part of the path.
const GLOB_MAGIC = /[*?[{]|[!@+]\(|\([^/)]*\|/;

function staticBaseDir(absGlob, fallbackBase) {
  const metaIdx = absGlob.search(GLOB_MAGIC);
  if (metaIdx === -1) {
    return absGlob.endsWith('/') ? absGlob.slice(0, -1) || '/' : path.posix.dirname(absGlob);
  }
  const prefix = absGlob.slice(0, metaIdx);
  if (!prefix) {
    return fallbackBase;
  }
  if (prefix.endsWith('/')) {
    return prefix.length > 1 ? prefix.slice(0, -1) : '/';
  }
  return path.posix.dirname(prefix);
}

async function resolveGlobPattern(rawGlob, rootPosix, importerPosix, resolveFn, base) {
  const isNegated = rawGlob.startsWith('!');
  const pat = isNegated ? rawGlob.slice(1) : rawGlob;
  const importerDir = path.posix.dirname(importerPosix);
  let dir = importerDir;
  if (typeof base === 'string' && base.length > 0) {
    dir = base.startsWith('/') ? path.posix.join(rootPosix, base) : path.posix.resolve(importerDir, base);
  }
  let resolved;
  if (pat.startsWith('/')) {
    resolved = path.posix.join(rootPosix, pat.slice(1));
  } else if (pat.startsWith('./')) {
    resolved = path.posix.join(dir, pat.slice(2));
  } else if (pat.startsWith('../')) {
    resolved = path.posix.join(dir, pat);
  } else if (pat.startsWith('**')) {
    resolved = pat;
  } else {
    const isSubImportsPattern = pat.startsWith('#') && pat.includes('*');
    const customRes = await resolveFn(pat, globResolveOptions(isSubImportsPattern));
    const candidate = toPosix(customRes || pat);
    if (!path.posix.isAbsolute(candidate)) {
      return null;
    }
    resolved = candidate;
  }
  const fallbackBase = typeof base === 'string' && base.length > 0 ? dir : rootPosix;
  return {
    isNegated,
    raw: rawGlob,
    resolved,
    staticBase: isNegated ? '' : resolveWithMissingAncestor(staticBaseDir(resolved, fallbackBase)),
  };
}

function normalizeQueryOption(options) {
  if (typeof options.query === 'string' && options.query.length > 0) {
    return options.query.startsWith('?') ? options.query : `?${options.query}`;
  }
  if (options.query && typeof options.query === 'object') {
    const keys = Object.keys(options.query);
    if (keys.length > 0) {
      const sp = new URLSearchParams();
      for (const k of keys.sort()) {
        sp.set(k, String(options.query[k]));
      }
      return `?${sp.toString()}`;
    }
  }
  if (typeof options.as === 'string' && options.as.length > 0) {
    return options.as.startsWith('?') ? options.as : `?${options.as}`;
  }
  return '';
}

export async function buildGlobRecord(call, viteRoot, importer, resolveFn) {
  const rootPosix = toPosix(viteRoot);
  const importerPosix = toPosix(importer);
  const base = typeof call.options.base === 'string' ? call.options.base : undefined;
  const affirmed = [];
  const negated = [];
  for (const g of call.globs) {
    const resolved = await resolveGlobPattern(g, rootPosix, importerPosix, resolveFn, base);
    if (!resolved) continue;
    if (resolved.isNegated) {
      negated.push(resolved.resolved);
    } else {
      affirmed.push({
        glob: resolved.raw,
        resolved: resolved.resolved,
        staticBase: resolved.staticBase,
      });
    }
  }
  if (affirmed.length === 0) {
    return null;
  }
  const query = normalizeQueryOption(call.options);
  return {
    importer,
    affirmed,
    negated,
    exhaustive: Boolean(call.options.exhaustive),
    hasQuery: query.length > 0,
    query,
  };
}
