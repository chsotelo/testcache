// Checks that every range tc empties is exactly the inside of a function body, as TypeScript
// parses the same source. Input: one JSON line per file ({path, data, ranges}, byte offsets).
'use strict';
const fs = require('node:fs');
const readline = require('node:readline');
const ts = require(process.argv[2]);

const KINDS = {
  '.js': ts.ScriptKind.JSX, '.mjs': ts.ScriptKind.JS, '.cjs': ts.ScriptKind.JS, '.jsx': ts.ScriptKind.JSX,
  '.ts': ts.ScriptKind.TS, '.mts': ts.ScriptKind.TS, '.cts': ts.ScriptKind.TS, '.tsx': ts.ScriptKind.TSX,
};

// Bodies and, in TypeScript, the object types that are the whole return of a function type:
// both are safe to empty, the second because types are erased.
function allowedBlocks(source) {
  const bodies = new Set();
  const types = new Set();
  const visit = (node) => {
    if (ts.isFunctionLike(node)) {
      if (node.body && ts.isBlock(node.body)) bodies.add(`${node.body.getStart(source) + 1}:${node.body.end - 1}`);
      if (ts.isFunctionTypeNode(node) && node.type && ts.isTypeLiteralNode(node.type)) {
        types.add(`${node.type.getStart(source) + 1}:${node.type.end - 1}`);
      }
    }
    ts.forEachChild(node, visit);
  };
  visit(source);
  return { bodies, types };
}

const totals = { files: 0, skipped: 0, ranges: 0, types: 0, violations: 0 };

async function main() {
  for await (const line of readline.createInterface({ input: fs.createReadStream(process.argv[3]), crlfDelay: Infinity })) {
    const { path, data, ranges } = JSON.parse(line);
    const buf = Buffer.from(data || '', 'base64');
    const text = buf.toString('utf8');
    const kind = KINDS[path.slice(path.lastIndexOf('.')).toLowerCase()];
    const source = ts.createSourceFile(path, text, ts.ScriptTarget.Latest, true, kind);
    if (source.parseDiagnostics.length > 0) {
      totals.skipped++;
      continue;
    }
    totals.files++;
    const { bodies, types } = allowedBlocks(source);
    // Byte offsets to UTF-16 ones, walking forward.
    let byte = 0;
    let unit = 0;
    const toUnit = (offset) => {
      unit += buf.toString('utf8', byte, offset).length;
      byte = offset;
      return unit;
    };
    for (const [from, to] of ranges || []) {
      const key = `${toUnit(from)}:${toUnit(to)}`;
      totals.ranges++;
      if (types.has(key)) totals.types++;
      else if (!bodies.has(key)) {
        totals.violations++;
        if (totals.violations <= 20) console.log(`VIOLATION ${path}: ${JSON.stringify(buf.toString('utf8', from, to).slice(0, 200))}`);
      }
    }
  }
  console.log(Object.entries(totals).map(([k, v]) => `${k}=${v}`).join(' '));
  process.exitCode = totals.violations > 0 ? 1 : 0;
}

main();
