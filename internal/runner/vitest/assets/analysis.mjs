// Static facts about the project's modules that no runtime record shows: import.meta.glob
// calls, side-effect imports, star re-exports and mocks. Read from each module as
// Vite transforms it.
import path from 'node:path';
import { JS_TS_EXTS, parseSourceProgram, stripQueryAndHash, useParsers } from './analysis-ast.mjs';
import { realpathSafe } from './main-util.mjs';
import { buildGlobRecord, collectGlobCalls } from './analysis-glob.mjs';
import { buildModuleFacts } from './analysis-imports.mjs';

export const GLOB_KEY = Symbol.for('testcache.importGlobs');

export const FACTS_KEY = Symbol.for('testcache.moduleFacts');

// Modules worth parsing: import.meta.glob, a bare `import 'x'` or a dynamic one, a star
// re-export or a mock.
const TRACKED_SYNTAX = /\b(?:import|require)\s*\(\s*['"`]|import\.meta\.glob|\bimport\s*(?:['"]|\{\s*\}\s*from)|\b(?:mock|doMock|importMock)\s*[(<]|\bexport\s*\*\s*from/;

const GLOB_SYNTAX = /import\.meta\.glob\s*[(<]/;

const STYLE_EXTS = new Set(['.css', '.scss', '.sass', '.less', '.styl', '.stylus', '.pcss', '.postcss']);

const NODE_MODULES = /[\\/]node_modules[\\/]/;

function sharedMap(key) {
  globalThis[key] = globalThis[key] instanceof Map ? globalThis[key] : new Map();
  return globalThis[key];
}

// Projects with their own roots transform a shared module each their own way: what every one
// of them found counts.
function addFacts(importer, found) {
  const all = sharedMap(FACTS_KEY);
  const merged = { ...all.get(importer) };
  for (const [key, value] of Object.entries(found)) {
    if (Array.isArray(value)) merged[key] = [...new Set([...(merged[key] || []), ...value])];
    else merged[key] = merged[key] || value;
  }
  all.set(importer, merged);
}

async function analyseModule({ code, id, viteRoot, pluginContext }) {
  const cleanId = stripQueryAndHash(id);
  if (!cleanId || cleanId.startsWith('\0') || cleanId.startsWith('virtual:') || !path.isAbsolute(cleanId)) return;
  if (NODE_MODULES.test(cleanId)) return;
  const importer = realpathSafe(cleanId);
  const program = await parseSourceProgram(cleanId, code);
  if (!program) {
    if (GLOB_SYNTAX.test(code)) addFacts(importer, { uncacheable: `tc could not parse ${path.basename(importer)}, which uses import.meta.glob` });
    return;
  }
  const resolveFn = (im, opt) => pluginContext.resolve(im, id, opt).then((r) => r?.id || im);
  const facts = await buildModuleFacts(program, viteRoot, resolveFn);
  if (facts) addFacts(importer, facts);
  const records = [];
  for (const call of collectGlobCalls(program)) {
    if (!call) {
      addFacts(importer, { uncacheable: `tc cannot read the arguments of an import.meta.glob in ${path.basename(importer)}` });
      continue;
    }
    const rec = await buildGlobRecord(call, viteRoot, importer, resolveFn);
    if (rec) records.push(rec);
  }
  if (records.length > 0) {
    sharedMap(GLOB_KEY).set(importer, [...(sharedMap(GLOB_KEY).get(importer) || []), ...records]);
  }
}

// createAnalysisPlugins returns the plugin that reads the project's JavaScript and TypeScript
// before any other transform, and the one that reads every other kind of module once the
// project's own plugins have turned it into JavaScript.
export function createAnalysisPlugins(defaultRoot, vite) {
  useParsers(vite);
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
