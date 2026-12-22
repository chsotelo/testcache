// Static facts about the project's modules that no runtime record shows: import.meta.glob
// calls, side-effect imports, star re-exports and factory-less mocks. Read from each module as
// Vite transforms it.
import fs from 'node:fs';
import path from 'node:path';

export const GLOB_KEY = Symbol.for('testcache.importGlobs');
export const FACTS_KEY = Symbol.for('testcache.moduleFacts');
const MOCKS_DIR = '__mocks__';
const MOCK_OBJECTS = new Set(['vi', 'vitest']);
const MOCK_METHODS = new Set(['mock', 'doMock', 'importMock']);
// Modules worth parsing: import.meta.glob, a bare `import 'x'` or a dynamic one, a star
// re-export or a mock.
const TRACKED_SYNTAX = /\b(?:import|require)\s*\(\s*['"`]|import\.meta\.glob|\bimport\s*(?:['"]|\{\s*\}\s*from)|\b(?:mock|doMock|importMock)\s*(?:<[^()]*>)?\(|\bexport\s*\*\s*from/;
const GLOB_SYNTAX = /import\.meta\.glob\s*[(<]/;
const INVALID_AST_VAL = Symbol('invalid');
const JS_TS_EXTS = new Set(['.js', '.jsx', '.mjs', '.cjs', '.ts', '.tsx', '.mts', '.cts']);
const STYLE_EXTS = new Set(['.css', '.scss', '.sass', '.less', '.styl', '.stylus', '.pcss', '.postcss']);
const NODE_MODULES = /[\\/]node_modules[\\/]/;

let viteParsers = {};

function realpathSafe(p) {
  try {
    return fs.realpathSync(p);
  } catch {
    return path.resolve(p);
  }
}

function resolveWithMissingAncestor(absPath) {
  const tail = [];
  let cur = absPath;
  for (;;) {
    try {
      return path.join(fs.realpathSync(cur), ...tail);
    } catch {
      const parent = path.dirname(cur);
      if (parent === cur) return absPath;
      tail.unshift(path.basename(cur));
      cur = parent;
    }
  }
}

function toPosix(p) {
  return p.split(path.sep).join('/');
}

function stripQueryAndHash(raw) {
  let s = raw || '';
  const qIdx = s.indexOf('?');
  if (qIdx !== -1) s = s.slice(0, qIdx);
  const hIdx = s.indexOf('#');
  if (hIdx !== -1) s = s.slice(0, hIdx);
  return s;
}

async function parseSourceProgram(cleanId, code) {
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

async function parseStripped(cleanId, code) {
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

function walkAst(node, onNode) {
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

function extractStringLiteral(node) {
  if (!node) return null;
  if (node.type === 'Literal' && typeof node.value === 'string') {
    return node.value;
  }
  if (node.type === 'TemplateLiteral' && node.expressions?.length === 0 && node.quasis?.length === 1) {
    return node.quasis[0].value.cooked ?? node.quasis[0].value.raw ?? null;
  }
  return null;
}

function extractRawGlobs(argNode) {
  if (!argNode) return null;
  if (argNode.type === 'ArrayExpression') {
    const out = [];
    for (const el of argNode.elements || []) {
      if (!el) continue;
      const s = extractStringLiteral(el);
      if (s === null) return null;
      out.push(s);
    }
    return out;
  }
  const single = extractStringLiteral(argNode);
  return single === null ? null : [single];
}

function evalStaticAstNode(node) {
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

function collectGlobCalls(program) {
  const calls = [];
  walkAst(program, (node) => {
    if (node.type !== 'CallExpression' || !isImportMetaGlobCallee(node.callee)) {
      return;
    }
    if (!node.arguments || node.arguments.length < 1 || node.arguments.length > 2) {
      return;
    }
    const globs = extractRawGlobs(node.arguments[0]);
    if (!globs || globs.length === 0) {
      return;
    }
    let options = {};
    if (node.arguments[1]) {
      const evaluated = evalStaticAstNode(node.arguments[1]);
      if (evaluated && typeof evaluated === 'object' && !Array.isArray(evaluated)) {
        options = evaluated;
      }
    }
    calls.push({ globs, options });
  });
  return calls;
}

function staticBaseDir(absGlob, fallbackBase) {
  let metaIdx = -1;
  for (let i = 0; i < absGlob.length; i++) {
    const ch = absGlob[i];
    if (ch === '*' || ch === '?' || ch === '[' || ch === '{') {
      metaIdx = i;
      break;
    }
  }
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
    const customRes = await resolveFn(pat, {
      custom: { 'vite:import-glob': { isSubImportsPattern } },
    });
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

async function buildGlobRecord(call, viteRoot, importer, resolveFn) {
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

// `import './x'` (no bindings) is imported for its side effects alone: nothing of x is read, so
// V8 coverage may show no executed function in it even though the test depends on it.
function collectBareImports(program) {
  const specs = [];
  for (const node of program.body || []) {
    if (
      node.type === 'ImportDeclaration' &&
      node.importKind !== 'type' &&
      (node.specifiers || []).length === 0 &&
      typeof node.source?.value === 'string'
    ) {
      specs.push(node.source.value);
    }
  }
  return specs;
}

// vi.mock(path) / vi.doMock(path) without a factory: Vitest uses a __mocks__ file if one
// exists and automocks otherwise, so that file's existence is an input.
function collectFactorylessMocks(program) {
  const specs = [];
  walkAst(program, (node) => {
    const callee = node.type === 'CallExpression' ? node.callee : null;
    if (
      callee?.type !== 'MemberExpression' ||
      callee.computed ||
      callee.object?.type !== 'Identifier' ||
      !MOCK_OBJECTS.has(callee.object.name) ||
      !MOCK_METHODS.has(callee.property?.name)
    ) {
      return;
    }
    const [target, factory] = node.arguments || [];
    if (factory?.type === 'ArrowFunctionExpression' || factory?.type === 'FunctionExpression') {
      return;
    }
    const spec =
      extractStringLiteral(target) ??
      (target?.type === 'ImportExpression' ? extractStringLiteral(target.source) : null);
    if (spec) specs.push(spec);
  });
  return specs;
}

function isProjectFile(id) {
  return Boolean(id) && path.isAbsolute(id) && !id.includes('/node_modules/') && !id.includes('\\node_modules\\');
}

// Mirrors Vitest's findMockRedirect: a local module is redirected to <dir>/__mocks__/<file>;
// a package or builtin to a match inside <root>/__mocks__/<dir of spec>.
function mockCandidatePath(spec, resolvedId, viteRoot) {
  if (isProjectFile(resolvedId) && fs.existsSync(resolvedId)) {
    return path.join(path.dirname(resolvedId), MOCKS_DIR, path.basename(resolvedId));
  }
  return path.join(viteRoot, MOCKS_DIR, path.dirname(spec));
}

// `export * from` hands out another module's bindings through code of Vitest's own, so the
// barrel shows no executed function of its own.
function collectStarImports(program) {
  return (program.body || [])
    .filter((node) => node.type === 'ExportAllDeclaration' && !node.exported && node.exportKind !== 'type')
    .map((node) => node.source?.value)
    .filter((spec) => typeof spec === 'string');
}

// loadedSpec is the module an `import('x')` or `require('x')` call names.
function loadedSpec(node) {
  if (node?.type === 'ImportExpression') return extractStringLiteral(node.source);
  if (node?.type === 'CallExpression' && node.callee?.type === 'Identifier' && node.callee.name === 'require') {
    return extractStringLiteral(node.arguments?.[0]);
  }
  return null;
}

const PROMISE_CHAIN = new Set(['then', 'catch', 'finally']);

// discardedSpecs lists the modules an expression loads without keeping anything of them:
// `await import('x')`, `void import('x')`, `import('x').then(() => ...)` or the same inside
// `Promise.all([...])`. A callback with a parameter receives the module, so its bindings are
// read or not like any others.
function discardedSpecs(node) {
  if (!node) return [];
  if (node.type === 'AwaitExpression' || (node.type === 'UnaryExpression' && node.operator === 'void')) {
    return discardedSpecs(node.argument);
  }
  if (node.type === 'ChainExpression' || node.type === 'ParenthesizedExpression') return discardedSpecs(node.expression);
  const spec = loadedSpec(node);
  if (spec) return [spec];
  const callee = node.type === 'CallExpression' ? node.callee : null;
  if (callee?.type !== 'MemberExpression' || callee.computed) return [];
  if (PROMISE_CHAIN.has(callee.property?.name)) {
    const takesModule = callee.property.name === 'then' && (node.arguments?.[0]?.params?.length ?? 0) > 0;
    return takesModule ? [] : discardedSpecs(callee.object);
  }
  if (callee.object?.name === 'Promise' && node.arguments?.[0]?.type === 'ArrayExpression') {
    return node.arguments[0].elements.flatMap(discardedSpecs);
  }
  return [];
}

// collectDiscardedImports finds the statements that load a module for its side effects alone,
// which count like a bare `import 'x'`.
function collectDiscardedImports(program) {
  const specs = [];
  walkAst(program, (node) => {
    if (node.type === 'ExpressionStatement') specs.push(...discardedSpecs(node.expression));
  });
  return specs;
}

async function buildModuleFacts(program, viteRoot, resolveId) {
  const starTargets = [];
  let externalStar = false;
  for (const spec of collectStarImports(program)) {
    const resolved = stripQueryAndHash(await resolveId(spec));
    if (isProjectFile(resolved)) starTargets.push(realpathSafe(resolved));
    else externalStar = true;
  }
  const bareImports = [];
  for (const spec of [...collectBareImports(program), ...collectDiscardedImports(program)]) {
    const resolved = stripQueryAndHash(await resolveId(spec));
    if (isProjectFile(resolved)) bareImports.push(realpathSafe(resolved));
  }
  const mockCandidates = [];
  for (const spec of collectFactorylessMocks(program)) {
    const resolved = stripQueryAndHash(await resolveId(spec));
    mockCandidates.push(resolveWithMissingAncestor(mockCandidatePath(spec, resolved, viteRoot)));
  }
  return bareImports.length + mockCandidates.length + starTargets.length > 0 || externalStar
    ? { bareImports, mockCandidates, starTargets, externalStar }
    : null;
}


function sharedMap(key) {
  globalThis[key] = globalThis[key] instanceof Map ? globalThis[key] : new Map();
  return globalThis[key];
}

async function analyseModule({ code, id, viteRoot, pluginContext }) {
  const cleanId = stripQueryAndHash(id);
  if (!cleanId || cleanId.startsWith('\0') || cleanId.startsWith('virtual:') || !path.isAbsolute(cleanId)) return;
  if (NODE_MODULES.test(cleanId)) return;
  const importer = realpathSafe(cleanId);
  const program = await parseSourceProgram(cleanId, code);
  if (!program) {
    if (GLOB_SYNTAX.test(code)) {
      const facts = sharedMap(FACTS_KEY);
      facts.set(importer, { ...facts.get(importer), uncacheable: `tc could not parse ${path.basename(importer)}, which uses import.meta.glob` });
    }
    return;
  }
  const resolveFn = (im, opt) => pluginContext.resolve(im, id, opt).then((r) => r?.id || im);
  const facts = await buildModuleFacts(program, viteRoot, resolveFn);
  if (facts) {
    sharedMap(FACTS_KEY).set(importer, { ...sharedMap(FACTS_KEY).get(importer), ...facts });
  }
  const records = [];
  for (const call of collectGlobCalls(program)) {
    const rec = await buildGlobRecord(call, viteRoot, importer, resolveFn);
    if (rec) records.push(rec);
  }
  if (records.length > 0) {
    sharedMap(GLOB_KEY).set(importer, records);
  }
}

// createAnalysisPlugins returns the plugin that reads the project's JavaScript and TypeScript
// before any other transform, and the one that reads every other kind of module once the
// project's own plugins have turned it into JavaScript.
export function createAnalysisPlugins(defaultRoot, vite) {
  viteParsers = vite;
  sharedMap(GLOB_KEY);
  sharedMap(FACTS_KEY);
  let viteRoot = realpathSafe(defaultRoot);
  const plugin = (name, enforce, wanted) => ({
    name,
    ...(enforce ? { enforce } : {}),
    configResolved(resolved) {
      if (resolved?.root) viteRoot = realpathSafe(resolved.root);
    },
    transform: {
      filter: { code: TRACKED_SYNTAX },
      async handler(code, id) {
        if (!code || !TRACKED_SYNTAX.test(code)) return null;
        const ext = path.extname(stripQueryAndHash(id)).toLowerCase();
        if (wanted(ext)) await analyseModule({ code, id, viteRoot, pluginContext: this });
        return null;
      },
    },
  });
  return {
    early: plugin('testcache:import-glob', 'pre', (ext) => JS_TS_EXTS.has(ext)),
    late: plugin('testcache:late-analysis', '', (ext) => !JS_TS_EXTS.has(ext) && !STYLE_EXTS.has(ext)),
  };
}
