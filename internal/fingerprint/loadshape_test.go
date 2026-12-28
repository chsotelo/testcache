package fingerprint

import "testing"

func TestLoadShape(t *testing.T) {
	t.Parallel()
	same := []struct{ name, file, a, b string }{
		{"function body", "m.js", "export function f() { return 1; }", "export function f() { throw new Error('x'); }"},
		{"async generator expression", "m.js", "const g = async function* (a = 1) { yield a; };", "const g = async function* (a = 1) {};"},
		{"arrow block", "m.js", "export const f = (x) => { return x; };", "export const f = (x) => { return x + 1; };"},
		{"class members", "m.js", "class A extends mix({ k: 1 }) { constructor() { super(); this.a = 1; } get x() { return 1; } static async *[k]() { a(); } #p() { b(); } 'q'() {} }",
			"class A extends mix({ k: 1 }) { constructor() { super(); } get x() { return 2; } static async *[k]() {} #p() {} 'q'() { c(); } }"},
		{"typed function", "m.ts", "export function f<T extends object>(a: T): Promise<T[]> { return a; }", "export function f<T extends object>(a: T): Promise<T[]> { return []; }"},
		{"typed method", "m.ts", "class A<T> implements B<T> { m(a: T): a is string { return true; } }", "class A<T> implements B<T> { m(a: T): a is string { return false; } }"},
		{"nested in jsx", "m.tsx", "export function C() { return <p>{a}</p>; }", "export function C() { return <b/>; }"},
		{"comment", "m.js", "export const a = 1;", "// note\nexport const a = 1;"},
	}
	differ := []struct{ name, file, a, b string }{
		{"top-level throw", "m.js", "export function f() {}", "export function f() {}\nthrow new Error('x');"},
		{"constant", "m.js", "export const a = 1;", "export const a = 2;"},
		{"new export", "m.js", "export function f() {}", "export function f() {}\nexport function g() {}"},
		{"import", "m.js", "export function f() {}", "import './boom';\nexport function f() {}"},
		{"parameter default", "m.js", "export function f(a = 1) {}", "export function f(a = 2) {}"},
		{"expression arrow", "m.js", "export const f = () => 1;", "export const f = () => 2;"},
		{"if block", "m.js", "if (a) { x(1); }", "if (a) { x(2); }"},
		{"call then block", "m.js", "a()\n{ x(1); }", "a()\n{ x(2); }"},
		{"object literal", "m.js", "export const o = { a: 1 };", "export const o = { a: 2 };"},
		{"object method kept", "m.js", "export const o = { m() { return 1; } };", "export const o = { m() { return 2; } };"},
		{"static block", "m.js", "class A { static { x(1); } }", "class A { static { x(2); } }"},
		{"static field", "m.js", "class A { static a = f(1); m() {} }", "class A { static a = f(2); m() {} }"},
		{"decorator", "m.ts", "class A { @dec({ a: 1 }) m() {} }", "class A { @dec({ a: 2 }) m() {} }"},
		{"class in body position", "m.ts", "declare function f(): X\nclass A { static a = 1 }", "declare function f(): X\nclass A { static a = 2 }"},
		{"iife", "m.js", "(function () { side(1); })();", "(function () { side(2); })();"},
		{"arrow iife", "m.js", "(() => { side(1); })();", "(() => { side(2); })();"},
		{"vi.mock in body", "m.js", "function f() {}", "function f() { vi.mock('./a'); }"},
		{"import in body", "m.js", "function f() {}", "function f() { return import('./a'); }"},
		{"glob in body", "m.js", "function f() {}", "function f() { return import.meta.glob('./*.js', { eager: true }); }"},
		{"jsx in a .js body", "m.js", "function f() {}", "function f() { return <p/>; }"},
		{"unterminated string in body", "m.js", "function f() { return 'a'; }", "function f() { return 'a; }"},
		{"unbalanced body", "m.js", "function f() { g(); }", "function f() { g(; }"},
		{"unterminated template in body", "m.js", "function f() {}", "function f() { `; }"},
		{"brace in a string", "m.js", "function f() {} x('}');", "function f() {} x('{');"},
		{"unparenthesized toString", "m.js", "if (function () { return 1; }.toString().includes(\"2\")) a();", "if (function () { return 2; }.toString().includes(\"2\")) a();"},
		{"optional call", "m.js", "x(function () { return 1; }?.call())", "x(function () { return 2; }?.call())"},
		{"element access", "m.js", "x(function () { return 1; }[\"toString\"]())", "x(function () { return 2; }[\"toString\"]())"},
		{"grouped iife", "m.js", "((() => { return 1; }))();", "((() => { return 2; }))();"},
		{"ts as", "m.ts", "(function () { return 1; } as any).toString();", "(function () { return 2; } as any).toString();"},
		{"ts satisfies", "m.ts", "(function () { return 1; } satisfies F).toString();", "(function () { return 2; } satisfies F).toString();"},
		{"ts non-null", "m.ts", "(function () { return 1; }!).toString();", "(function () { return 2; }!).toString();"},
		{"tagged template", "m.js", "(function () { return 1; })`x`;", "(function () { return 2; })`x`;"},
		{"tagged template with substitution", "m.js", "(function () { return 1; })`x${a}`;", "(function () { return 2; })`x${a}`;"},
		{"css", "m.css", "a { color: red }", "a { color: blue }"},
	}
	digest := func(file, src string) string { return loadDigest(file, []byte(src)) }
	for _, c := range same {
		if digest(c.file, c.a) != digest(c.file, c.b) {
			a, _ := LoadShape(c.file, []byte(c.a))
			b, _ := LoadShape(c.file, []byte(c.b))
			t.Errorf("%s: shapes differ: %q and %q", c.name, a, b)
		}
	}
	for _, c := range differ {
		if digest(c.file, c.a) == digest(c.file, c.b) {
			t.Errorf("%s: %q and %q must not share a load hash", c.name, c.a, c.b)
		}
	}
}
