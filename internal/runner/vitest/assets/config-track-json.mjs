// Serves the JSON files of trackJson so that a test depends on the keys it reads.
import fs from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import { errorText, realpathSafe, reportTcEvent } from './main-util.mjs';
import { readJsonModule } from './vitest-main.mjs';

// Serves the JSON files of trackJson through worker-hooks.cjs, which notes the keys a test
// reads. Only the module Vite itself makes from the file is replaced: if evaluating it does
// not give back the JSON on disk, another plugin changed it, and the file stays a plain
// dependency. Running it here is safe for the same reason it is in a worker: it is the
// project's own build output, and it gets no globals but JSON.
export function createTrackJsonPlugin() {
  const tracked = new Set(JSON.parse(process.env.TESTCACHE_TRACK_JSON || '[]'));
  return {
    name: 'testcache:track-json',
    enforce: 'post',
    transform(code, id) {
      if (!id.endsWith('.json') || !path.isAbsolute(id) || !tracked.has(realpathSafe(id))) {
        return null;
      }
      const file = realpathSafe(id);
      const source = fs.readFileSync(file, 'utf8');
      const { names, body } = readJsonModule(code);
      let text;
      try {
        text = JSON.stringify(JSON.parse(source.codePointAt(0) === 0xfeff ? source.slice(1) : source));
        if (JSON.stringify(vm.runInNewContext(`(() => {${body}\n})()`, { JSON })) !== text) {
          reportTcEvent('js.config', 'warn', 'track_json_skipped', 'a trackJson file is tracked as a whole file: another plugin changes it', { file });
          return null;
        }
      } catch (err) {
        reportTcEvent('js.config', 'warn', 'track_json_skipped', 'a trackJson file is tracked as a whole file: it could not be read as JSON', {
          file,
          error: errorText(err),
        });
        return null;
      }
      return {
        code: [
          `const raw = JSON.parse(${JSON.stringify(text)});`,
          "const follow = globalThis[Symbol.for('testcache.followJson')];",
          `const json = follow ? follow(${JSON.stringify(file)}, raw) : raw;`,
          ...names.map((name) => `export const ${name} = json[${JSON.stringify(name)}];`),
          'export default json;',
        ].join('\n'),
        map: null,
      };
    },
  };
}
