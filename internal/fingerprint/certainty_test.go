package fingerprint

import (
	"os"
	"path/filepath"
	"testing"
)

// Each pair differs only in what one reading of an ambiguous position would take for a
// comment or drop. The two must not hash alike.
func TestAmbiguousPositionsKeepTheRestOfTheLine(t *testing.T) {
	const nbsp = "\u00a0"
	cases := map[string][3]string{
		"prefix not after a line break": {"a.js", "f()\n!/^\\/\\//.test(u) && g('rel')", "f()\n!/^\\/\\//.test(u) && g('ABS')"},
		"regex after a case block":      {"a.js", "switch (u) { case 1: {} /\\/\\//.test(u) && g(1)\n}", "switch (u) { case 1: {} /\\/\\//.test(u) && g(2)\n}"},
		"regex after a labelled block":  {"a.js", "l: {} /\\/\\//.test(u) && g(1)", "l: {} /\\/\\//.test(u) && g(2)"},
		"regex after a typed function":  {"a.ts", "function f(): Promise<void> {}\n/\\/\\//.test(u) && g(1)", "function f(): Promise<void> {}\n/\\/\\//.test(u) && g(2)"},
		"not after a typed function":    {"a.ts", "function f(): Promise<void> {} !/^\\/\\//.test(u) && g(1)", "function f(): Promise<void> {} !/^\\/\\//.test(u) && g(2)"},
		"regex after for of":            {"a.js", "for (const m of /\\/\\//[s](u).c(1)\n) g(m)", "for (const m of /\\/\\//[s](u).c(2)\n) g(m)"},
		"jsx after for of":              {"a.jsx", "for (const n of <b>t // t</b>.props.children\n) g(n)", "for (const n of <b>t // u</b>.props.children\n) g(n)"},
		"no-break space after return":   {"a.js", "function f() { return" + nbsp + "/\\/\\//.test(u) && 1\n}", "function f() { return" + nbsp + "/\\/\\//.test(u) && 2\n}"},
		"regex after debugger":          {"a.js", "debugger\n/\\/\\//.test(u) && g(1)", "debugger\n/\\/\\//.test(u) && g(2)"},
		"regex after an import":         {"a.js", "import a from 'a'\n/\\/\\//.test(u) && g(1)", "import a from 'a'\n/\\/\\//.test(u) && g(2)"},
		"comment above a hashbang":      {"a.mjs", "#!/usr/bin/env node\ng()", "// header\n#!/usr/bin/env node\ng()"},
		"greater-than in jsx text":      {"a.jsx", "const s = <p>\n  total >\n  {/* c */}\n  five\n</p>", "const s = <p>\n  total >\n  five\n</p>"},
		"css comment with a newline":    {"a.css", "div/*\n*/.foo {}", "div\n.foo {}"},
		"removal joins a call":          {"a.ts", "const a = b\ntype X = string\n(foo)()", "const a = b\n(foo)()"},
		"removal joins an index":        {"a.ts", "const a = b\ninterface X {}\n[1].map(g)", "const a = b\n[1].map(g)"},
		"removal joins a template":      {"a.ts", "const a = b\nimport type X from 'x'\n`t`", "const a = b\n`t`"},
		"removal joins a subtraction":   {"a.ts", "const a = b\ntype X = 1\n-c", "const a = b\n-c"},
		"removal on one line":           {"a.ts", "const a = b\ntype X = 1; (foo)()", "const a = b\n(foo)()"},
		"exported interface":            {"a.ts", "interface Foo {}\nexport const b = 1\nexport { b, Foo }", "export const b = 1\nexport { b, Foo }"},
		"exported alias as default":     {"a.ts", "type Foo = 1\nexport default Foo", "export default Foo"},
		"re-exported type import":       {"a.ts", "import type { Foo } from './f'\nexport { Foo }", "export { Foo }"},
		"pragma inside a type":          {"a.ts", "type A = { // @vitest-environment jsdom\n}", "type A = { // @vitest-environment node\n}"},
		"pragma after a type":           {"a.ts", "type A = 1 // @vitest-environment jsdom\nf()", "f()"},
		"pragma text in a type":         {"a.ts", "type A = '@vitest-environment jsdom'\nf()", "f()"},
		"the last module syntax":        {"a.tsx", "import type { A } from 'a'\nf(<b/>)", "f(<b/>)"},
	}
	for name, c := range cases {
		a := hashOf(t, c[0], c[1])
		if a == hashOf(t, c[0], c[2]) {
			t.Errorf("%s: equal hashes for\n%q\n%q", name, c[1], c[2])
		}
	}
}

// Keeping more must not cost the common edits their hit.
func TestCertainPositionsStillNormalize(t *testing.T) {
	cases := map[string][3]string{
		"regex after an if block":    {"a.ts", "if (a) { b() }\n/re/.test(s)", "if (a) { b() } // c\n/re/.test(s)"},
		"division after an operand":  {"a.ts", "const x = a / 2 / b", "const x = a / 2 / b // c"},
		"type moved without ;":       {"a.ts", "import a from 'a'\nexport const x = a", "import a from 'a'\ntype T = string\nexport const x = a"},
		"type before a keyword":      {"a.ts", "const a = b\nexport const x = a", "const a = b\ninterface I {}\nexport const x = a"},
		"type before a name":         {"a.ts", "const a = b\nrun(a)\nexport {}", "const a = b\ntype T = 1\nrun(a)\nexport {}"},
		"type after a semicolon":     {"a.ts", "const a = b;\n(run)()\nexport {}", "const a = b;\ntype T = 1\n(run)()\nexport {}"},
		"type re-exported as a type": {"a.ts", "export const x = 1;", "type A = 1;\nexport type { A };\nexport const x = 1;"},
		"comment after a for of":     {"a.ts", "for (const m of list) { g(m) }", "for (const m of list) { g(m) } // c"},
		"comment between jsx and ;":  {"a.jsx", "export const C = () => <a/>", "// c\nexport const C = () => <a/>"},
	}
	for name, c := range cases {
		for _, src := range c[1:] {
			if res := NormalizeSource(c[0], []byte(src)); !res.OK {
				t.Errorf("%s: fell back to the raw hash (%s): %q", name, res.Reason, src)
			}
		}
		if hashOf(t, c[0], c[1]) != hashOf(t, c[0], c[2]) {
			t.Errorf("%s: different hashes for\n%q\n%q", name, c[1], c[2])
		}
	}
}

func hashOf(t *testing.T, name, src string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := NewHasher(filepath.Dir(path), nil, nil).HashDependency(path)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// Go decodes half of a surrogate pair as U+FFFD; JavaScript keeps the two apart.
func TestJSONReadsTellLoneSurrogatesApart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "d.json")
	hash := func(content string) string {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := NewHasher(filepath.Dir(path), nil, nil).HashJSONReads(path, []string{`g["a"]`})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	for name, p := range map[string][2]string{
		"escaped value": {`{"a":"\ud800"}`, `{"a":"\ud801"}`},
		"invalid utf-8": {"{\"a\":\"\xfe\"}", "{\"a\":\"\xff\"}"},
	} {
		if hash(p[0]) == hash(p[1]) {
			t.Errorf("%s: different files answer the read alike", name)
		}
	}
	// A whole pair, and an escaped backslash, are still read key by key.
	for _, ok := range []string{`{"a":"\ud83d\ude00"}`, `{"a":"\\ud800"}`} {
		if got := hash(ok); got[:5] != "json:" {
			t.Errorf("%s was hashed whole: %s", ok, got)
		}
	}
}
