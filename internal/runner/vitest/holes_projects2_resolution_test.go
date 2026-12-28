package vitest

import (
	"strings"
	"testing"
)

const aliasPluginSource = `import fs from 'node:fs';
import path from 'node:path';
export default function aliasPlugin(dir, when) {
  let target;
  const load = () => {
    target = JSON.parse(fs.readFileSync(path.join(dir, 'alias.map.json'), 'utf8')).compilerOptions.paths['@alias/*'][0];
  };
  const hooks = {
    config: { config() { load(); } },
    configResolved: { configResolved() { load(); } },
    async: { async configResolved() {
      const text = await fs.promises.readFile(path.join(dir, 'alias.map.json'), 'utf8');
      target = JSON.parse(text).compilerOptions.paths['@alias/*'][0];
    } },
    buildStart: { buildStart() { load(); } },
    resolveId: {},
  };
  return {
    name: 'tc-alias',
    enforce: 'pre',
    ...hooks[when],
    resolveId(id) {
      if (!id.startsWith('@alias/')) return null;
      if (!target) load();
      return path.resolve(dir, target.replace('*', id.slice(7)) + '.js');
    },
  };
}
`

func aliasConfig(target string) string {
	return "{\"compilerOptions\":{\"paths\":{\"@alias/*\":[\"" + target + "\"]}}}\n"
}

// A plugin installed in node_modules that reads a project file outside load and transform.
func TestVitestProjectPluginHookReadsInvalidate(t *testing.T) {
	for _, when := range []string{"config", "configResolved", "async", "buildStart", "resolveId"} {
		t.Run(when, func(t *testing.T) {
			config := "import { fileURLToPath } from 'node:url';\nimport alias from 'tc-alias';\n" +
				"export default { plugins: [alias(fileURLToPath(new URL('.', import.meta.url)), '" + when + "')] };\n"
			warm := proj2Case{
				dir: "app",
				files: map[string]string{
					"app/package.json":                       "{\"type\":\"module\"}\n",
					"app/vitest.config.mjs":                  config,
					"app/node_modules/tc-alias/package.json": "{\"name\":\"tc-alias\",\"type\":\"module\",\"main\":\"index.js\"}\n",
					"app/node_modules/tc-alias/index.js":     aliasPluginSource,
					"app/alias.map.json":                     aliasConfig("./v1/*"),
					"app/v1/mod.js":                          "export default 1;\n",
					"app/v2/mod.js":                          "export default 2;\n",
					"app/a.test.js":                          testSource("import v from '@alias/mod';\nit('alias', () => { expect(v).toBe(1); });"),
				},
				change: map[string]string{"alias.map.json": aliasConfig("./v2/*")},
			}.run(t)
			if !strings.Contains(warm, "1 file, 1 cached") {
				t.Fatalf("an unchanged tree must hit:\n%s", warm)
			}
		})
	}
}

// The manifests and tsconfig files above a test file apply to it wherever its imports live.
func TestVitestProjectTestDirManifests(t *testing.T) {
	manifest := func(target string) string {
		if target == "v2" {
			return "{\"type\":\"module\",\"imports\":{\"#target\":\"./v2.js\"}}\n"
		}
		return "{\"type\":\"module\",\"imports\":{\"#target\":\"../shared/" + target + ".js\"}}\n"
	}
	tsconfig := func(define string) string {
		return "{\"compilerOptions\":{\"useDefineForClassFields\":" + define + "}}\n"
	}
	sibling := "import v from '../shared/v1';\nit('sibling', () => { expect(v).toBe(1); });\n"
	cases := map[string]proj2Case{
		"package imports": {
			files: map[string]string{
				"mono/sub/package.json": manifest("v1"),
				"mono/shared/v2.js":     "export default 2;\n",
				"mono/sub/a.test.ts":    testSource("import v from '#target';\nit('imports', () => { expect(v).toBe(1); });"),
			},
			change: map[string]string{"mono/sub/package.json": manifest("v2")},
		},
		"tsconfig edited": {
			files: map[string]string{
				"mono/sub/tsconfig.json": tsconfig("true"),
				"mono/sub/a.test.ts":     testSource(sibling + fieldsTest),
			},
			change: map[string]string{"mono/sub/tsconfig.json": tsconfig("false")},
		},
		"package.json created": {
			files: map[string]string{
				"mono/package.json":  "{\"type\":\"module\",\"imports\":{\"#target\":\"./shared/v1.js\"}}\n",
				"mono/sub/v2.js":     "export default 2;\n",
				"mono/sub/a.test.ts": testSource("import v from '#target';\nit('imports', () => { expect(v).toBe(1); });"),
			},
			change: map[string]string{"mono/sub/package.json": manifest("v2")},
		},
	}
	for name, c := range cases {
		c.files["mono/shared/v1.js"] = "export default 1;\n"
		c.args = []string{"mono/sub/a.test.ts"}
		c.files["vitest.config.ts"] = "export default { test: { include: ['mono/**/*.test.ts'] } };\n"
		t.Run(name, func(t *testing.T) { c.run(t) })
	}
}

// Vitest filters to the related files before it shards them.
func TestVitestRelatedShard(t *testing.T) {
	dir := setupFullFixtureCopy(t)
	writeProjectFile(t, dir, "rel/rel.config.ts", "export default { test: { include: ['rel/*.test.ts'] } };\n")
	writeProjectFile(t, dir, "rel/src.ts", "export const v = 1;\n")
	for _, name := range []string{"a", "b"} {
		writeProjectFile(t, dir, "rel/"+name+".test.ts", testSource("import { v } from './src';\nit('v', () => { expect(v).toBe(1); });"))
	}
	for _, name := range []string{"c", "d", "e", "f", "g", "h", "i", "j"} {
		writeProjectFile(t, dir, "rel/"+name+".test.ts", testSource("it('other', () => {});"))
	}
	all := []string{"--config", "rel/rel.config.ts"}
	if code, out := proj2TC(t, dir, all...); code != 0 {
		t.Fatalf("cold run failed:\n%s", out)
	}
	writeProjectFile(t, dir, "rel/src.ts", "export const v = 2;\n")
	for _, shard := range []string{"--shard=1/2", "--shard=2/2"} {
		args := append([]string{"related", "rel/src.ts", "--run", shard}, all...)
		plain, _ := proj2PlainRelated(t, dir, args...)
		code, out := proj2TC(t, dir, args...)
		t.Logf("%s plain=%d tc=%d %s", shard, plain, code, proj2Tail(out, 3))
		if plain != 0 && code == 0 {
			t.Fatalf("false pass on %s:\n%s", shard, out)
		}
	}
}
