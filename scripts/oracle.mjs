import { execFileSync, spawn } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import readline from 'node:readline';
import { fileURLToPath } from 'node:url';
import { loadCssEngine, loadEngines } from './oracle-engines.mjs';
import { generateCssVariants, generateJsVariants } from './oracle-variants.mjs';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const repoRoot = path.resolve(__dirname, '..');
const JS_EXTS = new Set(['.js', '.jsx', '.mjs', '.cjs', '.ts', '.tsx', '.mts', '.cts']);
const CSS_EXTS = new Set(['.css']);
const SKIP_DIRS = new Set(['node_modules', '.git', 'dist', 'build', '.next', 'coverage', '.turbo', '.cache']);

function parseCliArgs(argv) {
  const corpora = [];
  let hasherBin = '';
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    if (arg === '--corpus' && i + 1 < argv.length) {
      corpora.push(argv[++i]);
    } else if (arg === '--hasher' && i + 1 < argv.length) {
      hasherBin = argv[++i];
    } else if (!arg.startsWith('-')) {
      corpora.push(arg);
    }
  }
  if (corpora.length === 0) {
    corpora.push(path.join(repoRoot, 'testdata', 'fixture-vitest'));
    corpora.push(path.join(repoRoot, 'testdata', 'oracle-corpus'));
  }
  return { corpora, hasherBin };
}

function walkCorpusFiles(dir, out = []) {
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    if (entry.name.startsWith('.tmp-')) continue;
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) {
      if (!SKIP_DIRS.has(entry.name)) walkCorpusFiles(full, out);
      continue;
    }
    const ext = path.extname(entry.name).toLowerCase();
    if (JS_EXTS.has(ext) || CSS_EXTS.has(ext)) out.push(full);
  }
  return out;
}

class GoHashClient {
  constructor(binPath) {
    this.proc = spawn(binPath, ['-test.run=^TestOracleHelper$'], {
      env: { ...process.env, TC_ORACLE_HELPER: '1' },
      stdio: ['pipe', 'pipe', 'inherit'],
    });
    this.rl = readline.createInterface({ input: this.proc.stdout });
    this.pending = [];
    this.rl.on('line', (line) => {
      const resolve = this.pending.shift();
      if (resolve) resolve(JSON.parse(line));
    });
  }
  hash(filePath, content) {
    return new Promise((resolve, reject) => {
      this.pending.push(resolve);
      const payload = JSON.stringify({ path: filePath, contentBase64: Buffer.from(content, 'utf8').toString('base64') });
      this.proc.stdin.write(payload + '\n', (err) => {
        if (err) reject(err);
      });
    });
  }
  close() {
    this.rl.close();
    this.proc.stdin.end();
    this.proc.kill();
  }
}

// Two sources with one hash must compile alike under every compiler. A compiler that
// rejects both has nothing to say about the pair.
function disagreement(engines, a, b) {
  return engines.find((_, i) => (a.tx[i].ok || b.tx[i].ok) && !(a.tx[i].ok && b.tx[i].ok && a.tx[i].code === b.tx[i].code));
}

function transformAll(engines, file, code) {
  return Promise.all(engines.map((e) => e.run(file, code)));
}

async function evaluate(hasher, engines, file, variants) {
  const evaluated = [];
  for (const v of variants) {
    const [h, tx] = await Promise.all([hasher.hash(file, v.code), transformAll(engines, file, v.code)]);
    evaluated.push({ ...v, hash: h.hash, tx });
  }
  return evaluated;
}

// Every variant is compared with the first one that has its hash.
function compare(file, engines, evaluated, stats) {
  const byHash = new Map();
  for (const v of evaluated) {
    const first = byHash.get(v.hash);
    if (!first) {
      byHash.set(v.hash, v);
      continue;
    }
    stats.equalHashPairs++;
    const engine = disagreement(engines, first, v);
    if (engine) {
      stats.violations++;
      console.error(`VIOLATION ${file}: ${first.name} vs ${v.name} had equal hash ${v.hash} but ${engine.name} output differs\n  ${JSON.stringify(first.tx.map((t) => t.code ?? t.err).slice(0, 4)).slice(0, 600)}\n  ${JSON.stringify(v.tx.map((t) => t.code ?? t.err).slice(0, 4)).slice(0, 600)}`);
    }
  }
}

async function main() {
  const { corpora, hasherBin } = parseCliArgs(process.argv.slice(2));
  const testdata = path.join(repoRoot, 'testdata');
  const jsEngines = await loadEngines(testdata);
  const cssEngines = [await loadCssEngine(testdata)];
  const parser = jsEngines.find((e) => e.utils)?.utils;
  if (!parser) throw new Error('no parser: install the fixture-vitest dependencies');

  let builtTmpDir = '';
  let bin = hasherBin;
  if (!bin) {
    builtTmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'tc-oracle-'));
    bin = path.join(builtTmpDir, 'fingerprint.test');
    execFileSync('go', ['test', '-c', '-o', bin, './internal/fingerprint'], { cwd: repoRoot, stdio: 'inherit' });
  }
  const hasher = new GoHashClient(bin);
  const stats = { files: 0, skippedParse: 0, variants: 0, equalHashPairs: 0, violations: 0 };

  try {
    for (const file of corpora.flatMap((dir) => walkCorpusFiles(path.resolve(dir)))) {
      const src = fs.readFileSync(file, 'utf8');
      const isCss = CSS_EXTS.has(path.extname(file).toLowerCase());
      const engines = isCss ? cssEngines : jsEngines;
      if (!(await transformAll(engines, file, src)).some((t) => t.ok)) {
        stats.skippedParse++;
        continue;
      }
      stats.files++;
      const variants = isCss ? generateCssVariants(src) : generateJsVariants(file, src, parser.parseSync(file, src), parser.Visitor);
      stats.variants += variants.length;
      compare(file, engines, await evaluate(hasher, engines, file, variants), stats);
    }
  } finally {
    hasher.close();
    if (builtTmpDir) fs.rmSync(builtTmpDir, { recursive: true, force: true });
  }

  const names = jsEngines.map((e) => e.name).join(',');
  console.log(`oracle: engines=${names} files=${stats.files} skipped_parse=${stats.skippedParse} variants=${stats.variants} equal_hash_pairs=${stats.equalHashPairs} violations=${stats.violations}`);
  if (stats.violations > 0) process.exit(1);
}

main().catch((err) => {
  console.error(err);
  process.exit(1);
});
