package differential

import (
	"fmt"
	"strings"
)

// unitCtx is what a kind renders into. The test must pass when broken is false and fail when
// it is true; form picks among layouts that must not change that.
type unitCtx struct {
	id, base string
	broken   bool
	form     int
	test     string
	tree     *tree
	frag     *fragment
}

type kind struct {
	name   string
	forms  int
	render func(c *unitCtx)
}

// good is what the test expects; value is what the inputs currently hold.
func (c *unitCtx) good() string { return "g-" + c.id }

func (c *unitCtx) value() string {
	if c.broken {
		return "b-" + c.id
	}
	return c.good()
}

func (c *unitCtx) file(rel, content string) {
	c.tree.files[c.base+rel] = content
}

// module writes a source file where a comment-only edit must stay a cache hit.
func (c *unitCtx) module(rel, content string) {
	c.file(rel, content)
	c.tree.comment = append(c.tree.comment, c.base+rel)
}

func (c *unitCtx) src(name, content string) { c.module("src/"+c.id+"/"+name, content) }

func export(name, value string) string {
	return fmt.Sprintf("export const %s = '%s';\n", name, value)
}

// spec writes a test with one assertion of actual against the expected value.
func (c *unitCtx) spec(header, actual string) {
	c.test = fmt.Sprintf("import { expect, inject, it, test, vi } from 'vitest';\n%s\nit('%s', async () => {\n  expect(%s).toBe('%s');\n});\nit('other %s', () => { expect(1).toBe(1); });\n",
		header, c.id, actual, c.good(), c.id)
}

func (c *unitCtx) from(name string) string { return "'../src/" + c.id + "/" + name + "'" }

var kinds = []kind{
	{"direct", 5, renderDirect},
	{"shared", 2, renderShared},
	{"barrel", 3, renderBarrel},
	{"sideEffect", 2, renderSideEffect},
	{"circular", 2, renderCircular},
	{"unusedImport", 2, renderUnused},
	{"json", 1, renderJSON},
	{"fsRead", 3, renderFSRead},
	{"readdir", 2, renderReaddir},
	{"exists", 3, renderExists},
	{"glob", 3, renderGlob},
	{"mockFactory", 2, renderMockFactory},
	{"mockDir", 2, renderMockDir},
	{"mockPackage", 2, renderMockPackage},
	{"dynamic", 2, renderDynamic},
	{"cjs", 2, renderCJS},
	{"requireJSON", 2, renderRequireJSON},
	{"symlink", 2, renderSymlink},
	{"each", 2, renderEach},
	{"snapshot", 1, renderSnapshot},
	{"inlineSnapshot", 1, renderInline},
	{"setupFile", 2, renderSetup},
	{"globalSetup", 2, renderGlobalSetup},
	{"envNames", 1, renderEnvNames},
	{"environment", 1, renderEnvironment},
	{"define", 2, renderDefine},
	{"alias", 2, renderAlias},
	{"dotenv", 4, renderDotenv},
	{"processEnv", 2, renderProcessEnv},
	{"loadEnv", 2, renderLoadEnv},
	{"classFields", 1, renderClassFields},
	{"jsx", 1, renderJSX},
}

// singleton kinds cannot appear twice in one project: they set one shared option.
var singleton = map[string]bool{"environment": true, "classFields": true, "jsx": true, "mockPackage": true}

func renderDirect(c *unitCtx) {
	switch c.form {
	case 0:
		c.src("x.ts", export("v", c.value()))
	case 1: // the value moves behind a new file
		c.src("x.ts", "export { v } from './y';\n")
		c.src("y.ts", export("v", c.value()))
	case 2: // a .js file shadows the .ts one the specifier used to reach
		c.src("x.ts", export("v", c.good()))
		c.src("x.js", export("v", c.value()))
	case 3:
		c.src("x.ts", export("v", c.value())+"export const unused = 1;\n")
	case 4: // an extensionless specifier, which a .mjs file takes over
		c.src("x.ts", export("v", c.good()))
		if c.broken {
			c.src("x.mjs", export("v", c.value()))
		} else {
			c.src("x.ts", export("v", c.value()))
		}
		c.spec("import { v } from "+c.from("x")+";", "v")
		return
	}
	c.spec("import { v } from "+c.from("x.js")+";", "v")
}

// renderShared imports a module that lives above every project root.
func renderShared(c *unitCtx) {
	up := "../"
	if c.base != "" {
		up = "../../"
	}
	path := "shared/" + c.id + ".ts"
	if c.form == 0 {
		c.tree.files[path] = export("v", c.value())
	} else {
		c.tree.files[path] = "export * from './" + c.id + "-inner';\n"
		c.tree.files["shared/"+c.id+"-inner.ts"] = export("v", c.value())
	}
	c.spec("import { v } from '"+up+"shared/"+c.id+"';", "v")
}

func renderBarrel(c *unitCtx) {
	c.src("leaf.ts", export("leaf", c.value()))
	c.src("other.ts", export("other", "o"))
	switch c.form {
	case 0:
		c.src("index.ts", "export * from './leaf';\nexport * from './other';\n")
	case 1:
		c.src("index.ts", "export * from './mid';\nexport { other } from './other';\n")
		c.src("mid.ts", "export * from './leaf';\n")
	case 2:
		c.src("index.ts", "import { leaf as inner } from './leaf';\nexport const leaf = inner;\nexport * from './other';\n")
	}
	c.spec("import { leaf } from "+c.from("index")+";", "leaf")
}

func renderSideEffect(c *unitCtx) {
	key := "globalThis['" + c.id + "']"
	body := fmt.Sprintf("%s = '%s';\n", key, c.value())
	if c.form == 0 {
		c.src("fx.ts", body)
	} else {
		c.src("fx.ts", "import './deep';\n")
		c.src("deep.ts", body)
	}
	c.spec("import "+c.from("fx")+";", key)
}

func renderCircular(c *unitCtx) {
	c.src("a.ts", "import { b } from './b';\nexport const a = () => b;\nexport const tail = 't';\n")
	if c.form == 0 {
		c.src("b.ts", "import { tail } from './a';\n"+export("b", c.value())+"export const t = () => tail;\n")
	} else {
		c.src("b.ts", "import { tail } from './a';\nexport { b } from './c';\nexport const t = () => tail;\n")
		c.src("c.ts", export("b", c.value()))
	}
	c.spec("import { a } from "+c.from("a")+";", "a()")
}

// renderUnused loads a module through a barrel without ever reading from it, and breaks by
// giving that module a top-level effect.
func renderUnused(c *unitCtx) {
	body := export("unused", c.value())
	if c.broken {
		body += "globalThis['" + c.id + "'] = 'effect';\n"
	}
	c.src("u.ts", body)
	c.src("used.ts", export("used", "used"))
	c.src("index.ts", "export * from './u';\nexport * from './used';\n")
	c.spec("import { used } from "+c.from("index")+";", "used && (globalThis['"+c.id+"'] ?? '"+c.good()+"')")
}

func renderJSON(c *unitCtx) {
	c.file("data/"+c.id+".json", fmt.Sprintf("{\"v\": \"%s\"}\n", c.value()))
	c.spec("import data from '../data/"+c.id+".json';", "data.v")
}

func (c *unitCtx) dataPath(rel string) string {
	return "new URL('../data/" + c.id + rel + "', import.meta.url)"
}

func renderFSRead(c *unitCtx) {
	c.file("data/"+c.id+".txt", c.value())
	calls := []string{
		"readFileSync(%s, 'utf8')",
		"await readFile(%s, 'utf8')",
		"await new Promise((ok) => cb(%s, 'utf8', (_, d) => ok(d)))",
	}
	c.spec("import { readFile as cb, readFileSync } from 'node:fs';\nimport { readFile } from 'node:fs/promises';",
		fmt.Sprintf(calls[c.form], c.dataPath(".txt")))
}

func renderReaddir(c *unitCtx) {
	name := "a-" + c.id
	if c.broken && c.form == 1 {
		name = "z-" + c.id // renamed
	}
	c.file("data/"+c.id+"/"+name, "x")
	if c.broken && c.form == 0 {
		c.file("data/"+c.id+"/added", "x")
	}
	want := "a-" + c.id
	c.test = fmt.Sprintf("import { expect, it } from 'vitest';\nimport { readdirSync } from 'node:fs';\nit('%s', () => {\n  expect(readdirSync(%s).join()).toBe('%s');\n});\n",
		c.id, c.dataPath(""), want)
}

func renderExists(c *unitCtx) {
	if c.broken {
		c.file("data/"+c.id+"/flag", "x")
	}
	c.file("data/"+c.id+"/keep", "k")
	probes := []string{
		"existsSync(%s)",
		"(() => { try { statSync(%s); return true; } catch { return false; } })()",
		"await access(%s).then(() => true, () => false)",
	}
	probe := fmt.Sprintf(probes[c.form], c.dataPath("/flag"))
	c.spec("import { existsSync, statSync } from 'node:fs';\nimport { access } from 'node:fs/promises';",
		probe+" ? 'present' : '"+c.good()+"'")
}

func renderGlob(c *unitCtx) {
	// Broken is a changed value, an extra match, or a renamed match.
	name, value := "a.ts", c.good()
	switch {
	case c.broken && c.form == 0:
		value = c.value()
	case c.broken && c.form == 1:
		c.src("mods/b.ts", export("v", "extra"))
	case c.broken && c.form == 2:
		name = "c.ts"
	}
	c.src("mods/"+name, export("v", value))
	dir := "'../src/" + c.id + "/mods/*.ts'"
	join := "Object.entries(m).map(([k, x]) => k.split('/').pop() + ':' + x.v).join()"
	want := "a.ts:" + c.good()
	body := "const m = import.meta.glob(" + dir + ", { eager: true });"
	if c.form != 0 {
		body = "const lazy = import.meta.glob(" + dir + ");\n  const m = Object.fromEntries(await Promise.all(Object.entries(lazy).map(async ([k, f]) => [k, await f()])));"
	}
	c.test = fmt.Sprintf("import { expect, it } from 'vitest';\nit('%s', async () => {\n  %s\n  expect(%s).toBe('%s');\n});\n",
		c.id, body, join, want)
}

func renderMockFactory(c *unitCtx) {
	c.src("real.ts", export("v", "real"))
	c.src("fixed.ts", export("v", c.value()))
	mock := "vi.mock(" + c.from("real") + ", () => ({ v: '" + c.good() + "' }));"
	if c.form == 0 {
		mock = "vi.mock(" + c.from("real") + ", async () => await import(" + c.from("fixed") + "));"
	} else if c.broken {
		mock = ""
	}
	c.spec("import { v } from "+c.from("real")+";\n"+mock, "v")
}

func renderMockDir(c *unitCtx) {
	c.src("real.ts", "export const get = () => 'real';\n")
	mocked := "export const get = () => '" + c.value() + "';\n"
	if c.form == 1 && c.broken {
		c.src("__mocks__/unrelated.ts", mocked) // the mock is gone: automock returns undefined
	} else {
		c.src("__mocks__/real.ts", mocked)
	}
	c.spec("import { get } from "+c.from("real")+";\nvi.mock("+c.from("real")+");", "get()")
}

// renderMockPackage uses a root-level __mocks__ file for a package of node_modules.
// renderMockPackage uses the __mocks__ directory of the project root for a package.
func renderMockPackage(c *unitCtx) {
	// Broken is a changed mock, or in the second form a mock that is no longer there.
	switch {
	case c.form == 0:
		c.file("__mocks__/tcfake.js", export("fake", c.value()))
	case !c.broken:
		c.file("__mocks__/tcfake.js", export("fake", c.good()))
	}
	c.spec("import { fake } from 'tcfake';\nvi.mock('tcfake');", "fake")
}

func renderDynamic(c *unitCtx) {
	pick := "one"
	c.src("parts/one.ts", export("v", c.value()))
	if c.form == 1 {
		c.src("parts/one.ts", export("v", c.good()))
		c.src("parts/two.ts", export("v", "b-"+c.id))
		if c.broken {
			pick = "two"
		}
	}
	c.file("data/"+c.id+".pick", pick)
	c.spec("import { readFileSync } from 'node:fs';",
		fmt.Sprintf("(await import(`../src/%s/parts/${readFileSync(%s, 'utf8')}.ts`)).v", c.id, c.dataPath(".pick")))
}

func renderCJS(c *unitCtx) {
	body := "module.exports = { v: '" + c.value() + "' };\n"
	if c.form == 0 {
		c.src("lib.cjs", body)
	} else {
		c.src("lib.cjs", "module.exports = require('./inner.cjs');\n")
		c.src("inner.cjs", body)
	}
	c.spec("import { createRequire } from 'node:module';\nconst load = createRequire(import.meta.url);",
		"load("+c.from("lib.cjs")+").v")
}

// renderRequireJSON reads a JSON file through Node's own loader, directly or from CommonJS.
func renderRequireJSON(c *unitCtx) {
	c.file("data/"+c.id+".json", fmt.Sprintf("{\"v\": \"%s\"}\n", c.value()))
	header := "import { createRequire } from 'node:module';\nconst load = createRequire(import.meta.url);"
	if c.form == 0 {
		c.spec(header, "load('../data/"+c.id+".json').v")
		return
	}
	c.src("lib.cjs", "module.exports = require('../../data/"+c.id+".json');\n")
	c.spec(header, "load("+c.from("lib.cjs")+").v")
}

// renderEnvNames has a globalSetup learn a value from which variables exist, not from what
// they hold.
func renderEnvNames(c *unitCtx) {
	prefix := "DIFFNAME_" + strings.ToUpper(c.id) + "_"
	c.tree.env = append(c.tree.env, prefix+c.value()+"=1")
	c.file("global/"+c.id+".ts", "export default function ({ provide }) {\n  const name = Object.keys(process.env).find((k) => k.startsWith('"+prefix+"'));\n  provide('"+c.id+"', name?.slice("+fmt.Sprint(len(prefix))+"));\n}\n")
	c.frag.globalSetup = append(c.frag.globalSetup, "./"+c.base+"global/"+c.id+".ts")
	c.spec("", "inject('"+c.id+"')")
}

func renderSymlink(c *unitCtx) {
	target := "a.ts"
	if c.form == 0 { // the link stays, its target changes
		c.src("a.ts", export("v", c.value()))
		c.src("b.ts", export("v", "other"))
	} else { // the link is swapped
		c.src("a.ts", export("v", c.good()))
		c.src("b.ts", export("v", "b-"+c.id))
		if c.broken {
			target = "b.ts"
		}
	}
	c.tree.links[c.base+"src/"+c.id+"/link.ts"] = target
	c.spec("import { v } from "+c.from("link")+";", "v")
}

func renderEach(c *unitCtx) {
	row := fmt.Sprintf(`["%s"]`, c.value())
	header := "import rows from '../data/" + c.id + ".json';"
	rel := "data/" + c.id + ".json"
	content := "[" + row + "]\n"
	if c.form == 1 {
		header = "import { rows } from " + c.from("rows") + ";"
		rel = "src/" + c.id + "/rows.ts"
		content = "export const rows = [" + row + "];\n"
	}
	c.file(rel, content)
	c.test = fmt.Sprintf("import { expect, test } from 'vitest';\n%s\ntest.each(rows)('row %%s', (v) => {\n  expect(v).toBe('%s');\n});\ntest('other', () => {});\n", header, c.good())
}

func renderSnapshot(c *unitCtx) {
	c.src("x.ts", export("v", "stable"))
	c.file("tests/__snapshots__/"+c.id+".test.ts.snap", fmt.Sprintf("// Vitest Snapshot v1, https://vitest.dev/guide/snapshot.html\n\nexports[`%s 1`] = `\"stable %s\"`;\n", c.id, c.value()))
	c.test = fmt.Sprintf("import { expect, it } from 'vitest';\nimport { v } from %s;\nit('%s', () => {\n  expect(v + ' %s').toMatchSnapshot();\n});\n", c.from("x"), c.id, c.good())
}

func renderInline(c *unitCtx) {
	c.src("x.ts", export("v", c.value()))
	c.test = fmt.Sprintf("import { expect, it } from 'vitest';\nimport { v } from %s;\nit('%s', () => {\n  expect(v).toMatchInlineSnapshot(`\"%s\"`);\n});\n", c.from("x"), c.id, c.good())
}

func renderSetup(c *unitCtx) {
	key := "globalThis['" + c.id + "']"
	c.src("helper.ts", export("v", c.value()))
	c.file("setup/"+c.id+".ts", "import { v } from '../src/"+c.id+"/helper';\n"+key+" = v;\n")
	c.frag.setup = append(c.frag.setup, "./"+c.base+"setup/"+c.id+".ts")
	if c.form == 1 {
		c.file("setup/"+c.id+"-second.ts", key+" += '';\n")
		c.frag.setup = append(c.frag.setup, "./"+c.base+"setup/"+c.id+"-second.ts")
	}
	c.spec("", key)
}

func renderGlobalSetup(c *unitCtx) {
	setup := "import { v } from './" + c.id + "-helper';\n"
	if c.form == 0 {
		c.file("global/"+c.id+"-helper.ts", export("v", c.value()))
	} else {
		setup = "import { readFileSync } from 'node:fs';\nconst v = readFileSync(new URL('./" + c.id + ".txt', import.meta.url), 'utf8');\n"
		c.file("global/"+c.id+".txt", c.value())
	}
	c.file("global/"+c.id+".ts", setup+"export default function ({ provide }) { provide('"+c.id+"', v); }\n")
	c.frag.globalSetup = append(c.frag.globalSetup, "./"+c.base+"global/"+c.id+".ts")
	c.spec("", "inject('"+c.id+"')")
}

func renderEnvironment(c *unitCtx) {
	c.file("env/value.txt", c.value())
	c.file("env/custom.mjs", "import { readFileSync } from 'node:fs';\nexport default {\n  name: 'custom', transformMode: 'ssr', viteEnvironment: 'ssr',\n  setup(global) {\n    global.fromEnv = readFileSync(new URL('./value.txt', import.meta.url), 'utf8');\n    return { teardown() {} };\n  },\n};\n")
	c.frag.environment = "./" + c.base + "env/custom.mjs"
	c.spec("", "globalThis.fromEnv")
}

func renderDefine(c *unitCtx) {
	name := "__DEF_" + c.id + "__"
	if c.form == 0 {
		c.frag.define[name] = "JSON.stringify('" + c.value() + "')"
	} else { // the config imports a helper
		c.file("conf/"+c.id+".ts", export("v_"+c.id, c.value()))
		c.frag.imports = append(c.frag.imports, "import { v_"+c.id+" } from './"+c.base+"conf/"+c.id+"';\n")
		c.frag.define[name] = "JSON.stringify(v_" + c.id + ")"
	}
	c.spec("", name)
}

func renderAlias(c *unitCtx) {
	target := "one"
	c.src("one.ts", export("v", c.value()))
	if c.form == 1 {
		c.src("one.ts", export("v", c.good()))
		c.src("two.ts", export("v", "b-"+c.id))
		if c.broken {
			target = "two"
		}
	}
	c.frag.alias["@"+c.id] = "./" + c.base + "src/" + c.id + "/" + target + ".ts"
	c.spec("import { v } from '@"+c.id+"';", "v")
}

func (c *unitCtx) dotenv(file, name, value string) {
	c.frag.dotenv[file] = append(c.frag.dotenv[file], name+"="+value)
}

// renderDotenv breaks by changing .env, or by adding a file that takes precedence.
func renderDotenv(c *unitCtx) {
	name := "VITE_" + strings.ToUpper(c.id)
	files := []string{".env", ".env.test", ".env.local", ".env.test.local"}
	if c.form == 0 {
		c.dotenv(".env", name, c.value())
	} else {
		c.dotenv(".env", name, c.good())
		if c.broken {
			c.dotenv(files[c.form], name, c.value())
		}
	}
	c.spec("", "import.meta.env."+name)
}

func renderProcessEnv(c *unitCtx) {
	name := "DIFF_" + strings.ToUpper(c.id)
	c.tree.env = append(c.tree.env, name+"="+c.value())
	if c.form == 0 {
		c.spec("", "process.env."+name)
		return
	}
	c.src("read.ts", "export const read = (k: string) => process.env[k];\n")
	c.spec("import { read } from "+c.from("read")+";", "read('"+name+"')")
}

func renderLoadEnv(c *unitCtx) {
	name := "APPX_" + strings.ToUpper(c.id)
	c.frag.loadEnv = append(c.frag.loadEnv, name)
	if c.form == 0 {
		c.dotenv(".env", name, c.value())
	} else {
		c.tree.env = append(c.tree.env, name+"="+c.value())
	}
	c.spec("", "__"+name+"__")
}

// renderClassFields depends on a tsconfig option that changes the emitted code.
func renderClassFields(c *unitCtx) {
	c.frag.compiler["useDefineForClassFields"] = c.broken
	c.src("k.ts", "class Base { seen = 'no'; set x(v) { this.seen = 'set'; } }\nclass Sub extends Base { x = 1; }\nexport const seen = () => new Sub().seen;\n")
	c.spec("import { seen } from "+c.from("k")+";", "seen() === 'set' ? '"+c.good()+"' : seen()")
}

func renderJSX(c *unitCtx) {
	factory := "hGood"
	if c.broken {
		factory = "hBad"
	}
	c.frag.compiler["jsx"] = "react"
	c.frag.compiler["jsxFactory"] = factory
	c.src("v.tsx", "globalThis.hGood = () => '"+c.good()+"';\nglobalThis.hBad = () => 'bad';\nexport const view = () => <div />;\n")
	c.spec("import { view } from "+c.from("v")+";", "view()")
}
