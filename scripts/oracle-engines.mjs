// The compilers the fixtures ship. Each turns a source file into the code that would run,
// with comments removed, so that two sources can be compared by what they do.
import fs from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';

const EMPTY_EXPORT = /^export \{\s*\};?$/gm;

function tidy(code) {
  // An "export {}" marks a module that only declared types, and a ";" on its own is an empty
  // statement: neither runs anything.
  return { ok: true, code: code.replace(EMPTY_EXPORT, '').replace(/^;\n/gm, '').replace(/;;+/g, ';').trim().replace(/^;/, '') };
}

function failed(err) {
  return { ok: false, err: String(err?.message || err) };
}

async function load(testdata, fixture, ...file) {
  const full = path.join(testdata, fixture, 'node_modules', ...file);
  return fs.existsSync(full) ? import(pathToFileURL(full).href) : null;
}

async function oxcEngine(testdata, fixture) {
  const vite = await load(testdata, fixture, 'vite', 'dist', 'node', 'index.js');
  const utils = await load(testdata, fixture, 'rolldown', 'dist', 'utils-index.mjs');
  if (!vite?.transformWithOxc || !utils) return null;
  return {
    name: `oxc:${fixture}`,
    utils,
    async run(filename, code) {
      try {
        // JSX compiled the way it runs: whitespace with a line break between children is not text.
        const res = await vite.transformWithOxc(code, filename, { sourcemap: false, jsx: { runtime: 'automatic', development: false } });
        const jsName = filename.replace(/\.(tsx?|mts|cts)$/i, '.js');
        const min = utils.minifySync(jsName, res.code, { compress: false, mangle: false, codegen: { removeWhitespace: false } });
        return min.errors?.length > 0 ? failed(min.errors[0].message) : tidy(min.code);
      } catch (err) {
        return failed(err);
      }
    },
  };
}

const ESBUILD_LOADERS = { '.js': 'jsx', '.jsx': 'jsx', '.mjs': 'js', '.cjs': 'js', '.ts': 'ts', '.mts': 'ts', '.cts': 'ts', '.tsx': 'tsx' };

async function esbuildEngine(testdata) {
  const esbuild = await load(testdata, 'fixture-vitest3', 'esbuild', 'lib', 'main.js');
  if (!esbuild) return null;
  const api = esbuild.default ?? esbuild;
  return {
    name: 'esbuild',
    async run(filename, code) {
      try {
        const loader = ESBUILD_LOADERS[path.extname(filename).toLowerCase()];
        return tidy(api.transformSync(code, { loader, jsx: 'automatic', legalComments: 'none', logLevel: 'silent' }).code);
      } catch (err) {
        return failed(err);
      }
    },
  };
}

async function typescriptEngine(testdata) {
  const mod = (await load(testdata, 'fixture-vitest3', 'typescript', 'lib', 'typescript.js'))
    ?? (await load(testdata, 'fixture-vitest', 'typescript', 'lib', 'typescript.js'));
  const ts = mod?.default ?? mod;
  if (!ts?.transpileModule) return null;
  const compilerOptions = {
    target: ts.ScriptTarget.ESNext,
    module: ts.ModuleKind.ESNext,
    jsx: ts.JsxEmit.ReactJSX,
    removeComments: true,
    isolatedModules: true,
    allowJs: true,
  };
  return {
    name: 'typescript',
    async run(filename, code) {
      try {
        const res = ts.transpileModule(code, { fileName: filename, reportDiagnostics: true, compilerOptions });
        return res.diagnostics?.length > 0 ? failed(res.diagnostics[0].messageText) : tidy(res.outputText);
      } catch (err) {
        return failed(err);
      }
    },
  };
}

export async function loadEngines(testdata) {
  const engines = await Promise.all([
    oxcEngine(testdata, 'fixture-vitest'),
    oxcEngine(testdata, 'fixture-vitest5'),
    esbuildEngine(testdata),
    typescriptEngine(testdata),
  ]);
  return engines.filter(Boolean);
}

export async function loadCssEngine(testdata) {
  const lightningcss = await load(testdata, 'fixture-vitest', 'lightningcss', 'node', 'index.mjs');
  if (!lightningcss) throw new Error('no css compiler: install the fixture-vitest dependencies');
  return {
    name: 'lightningcss',
    async run(filename, code) {
      try {
        return tidy(lightningcss.transform({ filename, code: Buffer.from(code, 'utf8'), minify: true }).code.toString('utf8'));
      } catch (err) {
        return failed(err);
      }
    },
  };
}
