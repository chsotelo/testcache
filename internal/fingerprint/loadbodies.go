package fingerprint

import (
	"bytes"
	"slices"
	"strings"
)

// Finding function bodies without a parser. Every rule names a position where a "{" can only
// open one (or a type literal, which is erased). Anything else stays in the shape.

// jsToken is a code token, as offsets in the normalized output.
type jsToken struct{ start, end int }

type bodyScan struct {
	src  []byte
	toks []jsToken
	// match pairs each bracket token with its partner.
	match []int
	// jsx holds where JSX elements start, for files a plain JS parser would reject with it.
	jsx []int
	// bodies are the brace tokens opening each function body found.
	bodies []int
}

// blankBodies empties the function bodies of normalized source. It returns src as given when
// the lexer cannot read it with certainty.
func blankBodies(src []byte, ext sourceExt) []byte {
	var out []byte
	pos := 0
	for _, r := range bodyRanges(src, ext) {
		out = append(out, src[pos:r[0]]...)
		pos = r[1]
	}
	return append(out, src[pos:]...)
}

// bodyRanges returns the [start, end) offsets inside the braces of the bodies to empty,
// outermost only, in order.
func bodyRanges(src []byte, ext sourceExt) [][2]int {
	l := lexJS(src, isJSXCapableExt(ext), true)
	// The offsets are those of the lexer's output, which must be the input itself.
	if l.errReason != "" || l.mode != modeCode || len(l.stack) > 0 || !bytes.Equal(l.out.Bytes(), src) {
		return nil
	}
	s := &bodyScan{src: src, toks: l.toks}
	if !isTypeScriptExt(ext) && ext != extJSX {
		s.jsx = l.jsx
	}
	s.pairBrackets()
	for i := range s.toks {
		switch s.text(i) {
		case "=>":
			s.addBody(i + 1)
		case "function":
			s.scanFunction(i)
		case "class":
			s.scanClass(i)
		}
	}
	slices.Sort(s.bodies)
	var out [][2]int
	for _, open := range s.bodies {
		start, end := s.toks[open].end, s.toks[s.match[open]].start
		if len(out) > 0 && start < out[len(out)-1][1] {
			continue
		}
		if start < end && s.blankable(open) {
			out = append(out, [2]int{start, end})
		}
	}
	return out
}

func (s *bodyScan) text(i int) string {
	if i < 0 || i >= len(s.toks) {
		return ""
	}
	return string(s.src[s.toks[i].start:s.toks[i].end])
}

func (s *bodyScan) isWord(i int) bool {
	t := s.text(i)
	return t != "" && (isJSIdentStart(t[0]) || t[0] >= 0x80 || t[0] == '#')
}

func (s *bodyScan) afterDot(i int) bool {
	p := s.text(i - 1)
	return p == "." || p == "?."
}

func (s *bodyScan) pairBrackets() {
	s.match = make([]int, len(s.toks))
	var open []int
	for i := range s.toks {
		s.match[i] = -1
		switch s.text(i) {
		case "(", "[", "{":
			open = append(open, i)
		case ")", "]", "}":
			if len(open) == 0 {
				continue
			}
			o := open[len(open)-1]
			open = open[:len(open)-1]
			s.match[o], s.match[i] = i, o
		}
	}
}

func (s *bodyScan) addBody(open int) {
	if s.text(open) == "{" && s.match[open] > open {
		s.bodies = append(s.bodies, open)
	}
}

// blankable reports a body whose text loading the module cannot depend on. Vite and Vitest
// read "import" and hoist "vi.mock" wherever they are written. A function invoked where it is
// written ran at load, whatever coverage made of it.
func (s *bodyScan) blankable(open int) bool {
	closing := s.match[open]
	for i := open + 1; i < closing; i++ {
		switch s.text(i) {
		case "import", "vi", "vitest":
			return false
		}
	}
	from, to := s.toks[open].start, s.toks[closing].start
	if slices.ContainsFunc(s.jsx, func(at int) bool { return at >= from && at <= to }) {
		return false
	}
	return !s.usedInPlace(closing + 1)
}

// usedInPlace reports that what follows a body, past any grouping parentheses, calls it,
// reads it (as toString does) or asserts its type on the way to either.
func (s *bodyScan) usedInPlace(i int) bool {
	for s.text(i) == ")" {
		i++
	}
	t := s.text(i)
	switch t {
	case "(", ".", "?.", "[", "!", "as", "satisfies":
		return true
	}
	return strings.HasPrefix(t, "`")
}

// scanFunction finds the body after the "function" keyword at i.
func (s *bodyScan) scanFunction(i int) {
	if s.afterDot(i) || s.text(i-1) == "declare" {
		return
	}
	j := i + 1
	if s.text(j) == "*" {
		j++
	}
	if s.isWord(j) {
		j++
	}
	if s.text(j) == "<" {
		j = s.skipTypeParams(j)
	}
	if s.text(j) == "(" && s.match[j] > j {
		s.bodyAfterParams(s.match[j])
	}
}

// skipTypeParams returns the token after the "<...>" at j, or -1 when it holds brackets.
func (s *bodyScan) skipTypeParams(j int) int {
	depth := 0
	for ; j < len(s.toks); j++ {
		switch s.text(j) {
		case "(", "{":
			return -1
		}
		depth += angleStep(s.text(j))
		if depth <= 0 {
			return j + 1
		}
	}
	return -1
}

func angleStep(t string) int {
	switch t {
	case "<":
		return 1
	case ">":
		return -1
	case ">>":
		return -2
	case ">>>":
		return -3
	}
	return 0
}

// bodyAfterParams takes the body that follows the ")" at closing, through a simple return
// type annotation.
func (s *bodyScan) bodyAfterParams(closing int) {
	j := closing + 1
	if s.text(j) != ":" {
		s.addBody(j)
		return
	}
	angle := 0
	for j++; j < len(s.toks); j++ {
		t := s.text(j)
		switch {
		case t == "{":
			if !s.opensTypeLiteral(j) && angle == 0 {
				s.addBody(j)
			}
			return
		case s.isWord(j):
			if isStatementWord(t) || (s.isWord(j-1) && !isTypeJoiner(t) && !isTypeJoiner(s.text(j-1))) {
				return
			}
		case angleStep(t) != 0:
			angle += angleStep(t)
		case t == "." || t == "|" || t == "&" || t == "[" || t == "]" || (t == "," && angle > 0):
		case t[0] == '"' || t[0] == '\'':
		default:
			return
		}
	}
}

func (s *bodyScan) opensTypeLiteral(j int) bool {
	switch s.text(j - 1) {
	case ":", "|", "&", "<", ",", "is", "extends", "keyof", "readonly":
		return true
	}
	return false
}

func isTypeJoiner(w string) bool {
	switch w {
	case "is", "keyof", "typeof", "asserts", "readonly", "unique", "extends":
		return true
	}
	return false
}

func isStatementWord(w string) bool {
	switch w {
	case "function", "class", "const", "let", "var", "export", "declare", "import", "type",
		"interface", "enum", "namespace", "module", "static", "async":
		return true
	}
	return false
}

// scanClass finds the methods, accessors and constructors of the class declared at i.
func (s *bodyScan) scanClass(i int) {
	// "class(" is a method that happens to be named so.
	if s.afterDot(i) || s.text(i+1) == "(" {
		return
	}
	open := s.classBrace(i + 1)
	if open < 0 {
		return
	}
	for j := open + 1; j < s.match[open]; j++ {
		t := s.text(j)
		if (t != "(" && t != "[" && t != "{") || s.match[j] < j {
			continue
		}
		if t == "(" && s.namesMethod(j-1) {
			s.bodyAfterParams(s.match[j])
		}
		j = s.match[j]
	}
}

func (s *bodyScan) namesMethod(i int) bool {
	t := s.text(i)
	if t == "" {
		return false
	}
	return s.isWord(i) || t == "]" || t == ">" || t == "*" || t[0] == '"' || t[0] == '\'' || isASCIIDigit(t[0])
}

// classBrace returns the "{" of the class body whose heading starts at j, or -1.
func (s *bodyScan) classBrace(j int) int {
	angle := 0
	for ; j < len(s.toks); j++ {
		t := s.text(j)
		switch {
		case t == "{":
			p := s.text(j - 1)
			if angle != 0 || p == "extends" || p == "implements" || p == "," || s.match[j] < j {
				return -1
			}
			return j
		case (t == "(" || t == "[") && s.match[j] > j:
			j = s.match[j]
		case angleStep(t) != 0:
			angle += angleStep(t)
		case s.isWord(j) || t == "." || t == "," || (t == "=" && angle > 0):
		default:
			return -1
		}
	}
	return -1
}
