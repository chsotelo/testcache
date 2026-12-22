package fingerprint

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Pieces whose neighbours are what the lexer can get wrong: statements with and without
// semicolons, regular expressions next to divisions, comments, type-only statements.
var fuzzStatements = []string{
	"let a = b", "let c = d;", "a = b / c / d", "(run)()", "[1, 2].map(run)",
	"`tail ${a}`", "-a", "+a", "++a", "a++", "!/^\\/\\//.test(u) && out.push(\"x\")",
	"/\\/\\//.test(u)", "/[/*]/.test(u)", "if (u) { run() }", "label: { run() }",
	"switch (u) { case 1: { run() } }", "const o = { a: 1 }", "const half = of / 2",
	"for (const m of /\\//g[Symbol.split](u)) run(m)", "function f(): Promise<void> {}",
	"function g(x) {\n  return\n  x\n}", "for (;;) {\n  break\n}", "type T = string", "type U = A | B", "interface I { a: 1 }",
	"type F = (x: number) =>\n  void", "export type E = keyof\n  T", "import type { Z } from 'z'",
	"export { I }", "export default T", "const s = \"// not a comment\"", "a<b", "x = y > z",
	"const n = m as Array<string>", "value!", "// note", "/* note\n*/", "/** @param a */",
	"a = b // tail / x", "a = b /* c */ / d",
}

var fuzzJSX = []string{
	"const v = <p>a // b</p>", "const w = (\n  <p>\n    text\n    {/* c */}\n    <b>x</b>\n  </p>\n)",
	"const k = <a href=\"//x\">{a / 2} // t</a>", "for (const n of <b>t // t</b>.props.children) run(n)",
}

func randomSource(r *rand.Rand, pieces []string) string {
	var b strings.Builder
	// Without repetition: a declaration twice is an error in a module and not in a script.
	for _, i := range r.Perm(len(pieces))[:3+r.IntN(6)] {
		b.WriteString(pieces[i])
		b.WriteString([]string{"\n", "\n", "\n", ";\n", " ", "\n\n"}[r.IntN(6)])
	}
	return b.String()
}

// Generated programs go through the same oracle as the corpus: variants with one hash must
// compile alike. The seed is fixed, so a failure reproduces.
func TestGeneratedSourcesAgreeWithTheOracle(t *testing.T) {
	root := oracleRepoRoot(t)
	dir := t.TempDir()
	if d := os.Getenv("TCDIR"); d != "" {
		dir = d
	}
	seed, _ := strconv.ParseUint(os.Getenv("TCSEED"), 10, 64)
	r := rand.New(rand.NewPCG(1+seed, 2))
	const files = 100
	for i := range files {
		ext, pieces := ".ts", fuzzStatements
		if i%4 == 0 {
			ext, pieces = ".tsx", append(append([]string{}, fuzzStatements...), fuzzJSX...)
		}
		path := filepath.Join(dir, fmt.Sprintf("gen%03d%s", i, ext))
		if err := os.WriteFile(path, []byte(randomSource(r, pieces)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runOracle(t, root, []string{dir})
}

// Random bytes that look like source must neither panic the lexer nor make it loop.
func TestNormalizeSurvivesRandomInput(t *testing.T) {
	alphabet := []string{
		"a", " ", "\n", "/", "*", "'", `"`, "`", "\\", "{", "}", "(", ")", "[", "]", "<", ">", "=",
		";", ":", ".", "!", "+", "-", "@", "#", "$", "of", "type", "interface", "export", "import",
		"for", "if", "return", "url(", "</", "/>", "<!--", "-->", "#!", "\u00a0", "\u2028", "\ufeff", "\xff",
	}
	exts := []string{".js", ".jsx", ".ts", ".tsx", ".css", ".mjs"}
	r := rand.New(rand.NewPCG(3, 4))
	start := time.Now()
	for i := range 40000 {
		var b strings.Builder
		for range r.IntN(60) {
			b.WriteString(alphabet[r.IntN(len(alphabet))])
		}
		NormalizeSource("x"+exts[i%len(exts)], []byte(b.String()))
	}
	if took := time.Since(start); took > time.Minute {
		t.Fatalf("normalizing small random inputs took %s", took)
	}
}
