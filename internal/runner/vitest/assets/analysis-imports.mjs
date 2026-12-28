// The imports of a module that run without showing in coverage: side-effect imports, star
// re-exports and mocks.
import fs from 'node:fs';
import path from 'node:path';
import { extractStringLiteral, resolveWithMissingAncestor, stripQueryAndHash, walkAst } from './analysis-ast.mjs';
import { realpathSafe } from './main-util.mjs';

const MOCKS_DIR = '__mocks__';

const MOCK_OBJECTS = new Set(['vi', 'vitest']);

const MOCK_METHODS = new Set(['mock', 'doMock', 'importMock']);

// `import './x'` (no bindings) is imported for its side effects alone: nothing of x is read, so
// V8 coverage may show no executed function in it even though the test depends on it.
export function collectBareImports(program) {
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

// The vi.mock, vi.doMock and vi.importMock calls of a module. Without a factory Vitest uses a
// __mocks__ file if one exists and automocks otherwise.
export function collectMocks(program) {
  const mocks = [];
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
    const hasFactory = factory?.type === 'ArrowFunctionExpression' || factory?.type === 'FunctionExpression';
    const spec =
      extractStringLiteral(target) ??
      (target?.type === 'ImportExpression' ? extractStringLiteral(target.source) : null);
    if (spec) mocks.push({ spec, hasFactory });
  });
  return mocks;
}

function isProjectFile(id) {
  return Boolean(id) && path.isAbsolute(id) && !id.includes('/node_modules/') && !id.includes('\\node_modules\\');
}

// Mirrors Vitest's findMockRedirect: a local module is redirected to <dir>/__mocks__/<file>;
// a package or builtin to a match inside <root>/__mocks__/<dir of spec>.
export function mockCandidatePath(spec, resolvedId, viteRoot) {
  if (isProjectFile(resolvedId) && fs.existsSync(resolvedId)) {
    return path.join(path.dirname(resolvedId), MOCKS_DIR, path.basename(resolvedId));
  }
  return path.join(viteRoot, MOCKS_DIR, path.dirname(spec));
}

// `export * from` hands out another module's bindings through code of Vitest's own, so the
// barrel shows no executed function of its own.
export function collectStarImports(program) {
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
export function collectDiscardedImports(program) {
  const specs = [];
  walkAst(program, (node) => {
    if (node.type === 'ExpressionStatement') specs.push(...discardedSpecs(node.expression));
  });
  return specs;
}

export async function buildModuleFacts(program, viteRoot, resolveId) {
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
  // Vitest resolves a mocked module that never loads: it has to be there, factory or not.
  const mockTargets = [];
  for (const { spec, hasFactory } of collectMocks(program)) {
    const resolved = stripQueryAndHash(await resolveId(spec));
    if (isProjectFile(resolved) && fs.existsSync(resolved)) mockTargets.push(realpathSafe(resolved));
    if (!hasFactory) mockCandidates.push(resolveWithMissingAncestor(mockCandidatePath(spec, resolved, viteRoot)));
  }
  return bareImports.length + mockCandidates.length + mockTargets.length + starTargets.length > 0 || externalStar
    ? { bareImports, mockCandidates, mockTargets, starTargets, externalStar }
    : null;
}
