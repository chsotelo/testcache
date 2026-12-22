package fingerprint

import "bytes"

// appendKept appends the code that stays. When a type-only statement was removed before it
// and the two sides could now read as one expression ("a = b" followed by "(f)()"), it puts
// the statement boundary back.
func appendKept(out, kept []byte, afterRemoval bool) []byte {
	if afterRemoval && couldJoin(out, kept) {
		out = append(out, ";\n"...)
	}
	return append(out, kept...)
}

func couldJoin(before, after []byte) bool {
	before = bytes.TrimRight(before, " \t\r\n\v\f")
	if len(before) == 0 || before[len(before)-1] == ';' {
		return false
	}
	i, ok := skipPreviewTrivia(after, 0)
	if !ok || i >= len(after) {
		return false
	}
	if bytes.IndexByte([]byte("([`+-*/.,<>=&|?:%^"), after[i]) >= 0 || bytes.HasPrefix(after[i:], []byte("!=")) {
		return true
	}
	switch word, _ := readWord(after, i); word {
	case "in", "instanceof", "as", "satisfies":
		return true
	default:
		return false
	}
}

// isModuleStatement reports an "import" or "export" declaration starting at s, which makes
// its file an ES module. "import(" and "import." are expressions.
func isModuleStatement(src []byte, s int) bool {
	word, i := readWord(src, s)
	if word == kwExport {
		return true
	}
	i = skipInlineSpace(src, i)
	return word == kwImport && i < len(src) && src[i] != '(' && src[i] != '.'
}

// mustKeepTypeStatement reports a type-only statement whose removal could change a run: it
// holds a comment or an environment pragma, or it declares a name that an export list or a
// default export mentions, which fails without the declaration.
func mustKeepTypeStatement(stmt []byte, exported map[string]bool) bool {
	if bytes.Contains(stmt, []byte("@vitest")) || bytes.Contains(stmt, []byte("@jest")) || hasComment(stmt) {
		return true
	}
	if len(exported) == 0 {
		return false
	}
	for _, name := range declaredNames(stmt) {
		if exported[name] {
			return true
		}
	}
	return false
}

func hasComment(src []byte) bool {
	for i := 0; i < len(src); i++ {
		if src[i] == '/' && i+1 < len(src) && (src[i+1] == '/' || src[i+1] == '*') {
			return true
		}
		if next, ok := skipTypeArgLiteralOrComment(src, i); ok && next > i {
			i = next - 1
		}
	}
	return false
}

// declaredNames returns the names a type-only statement brings into the file: the name of an
// alias or an interface, or every name an "import type" lists.
func declaredNames(stmt []byte) []string {
	word, i := readWord(stmt, 0)
	if word == kwExport {
		word, i = readSpacedWord(stmt, i)
	}
	switch word {
	case kwType, kwInterface:
		name, _ := readWord(stmt, skipInlineSpace(stmt, i))
		return []string{name}
	case kwImport:
		return allWords(stmt[i:])
	default:
		return nil
	}
}

func allWords(src []byte) []string {
	var words []string
	for i := 0; i < len(src); i++ {
		if next, ok := skipTypeArgLiteralOrComment(src, i); ok && next > i {
			i = next - 1
			continue
		}
		if isJSIdentStart(src[i]) || src[i] >= 0x80 {
			end := max(scanJSIdentEnd(src, i), i+1)
			words = append(words, string(src[i:end]))
			i = end - 1
		}
	}
	return words
}

// exportedNames returns the local names that "export { ... }" lists without "from",
// "export default <name>" and "export = <name>" refer to. It looks at every occurrence of
// the word, so a string can only make it keep more.
func exportedNames(src []byte) map[string]bool {
	names := make(map[string]bool)
	for from := 0; ; {
		i := bytes.Index(src[from:], []byte(kwExport))
		if i < 0 {
			return names
		}
		from += i + len(kwExport)
		addExportedNames(src, from, names)
	}
}

func addExportedNames(src []byte, pos int, names map[string]bool) {
	k, ok := skipPreviewTrivia(src, pos)
	if !ok || k >= len(src) {
		return
	}
	switch src[k] {
	case '{':
		addExportList(src, k+1, names)
		return
	case '=':
		k++
	default:
		word, end := readWord(src, k)
		if word != "default" {
			return
		}
		k = end
	}
	if k, ok = skipPreviewTrivia(src, k); ok {
		name, _ := readWord(src, k)
		names[name] = true
	}
}

func addExportList(src []byte, pos int, names map[string]bool) {
	length := bytes.IndexByte(src[pos:], '}')
	if length < 0 {
		return
	}
	if after, ok := skipPreviewTrivia(src, pos+length+1); ok {
		if word, _ := readWord(src, after); word == kwFrom {
			return
		}
	}
	for _, item := range bytes.Split(src[pos:pos+length], []byte(",")) {
		words := allWords(item)
		if len(words) == 0 || (len(words) > 1 && words[0] == kwType && words[1] != "as") {
			continue
		}
		names[words[0]] = true
	}
}

// lastWord returns the identifier that ends src, if one does.
func lastWord(src []byte) string {
	end := len(bytes.TrimRight(src, " \t\r"))
	start := end
	for start > 0 && isJSIdentCont(src[start-1]) {
		start--
	}
	return string(src[start:end])
}

// isTypeOperatorWord reports the words a type cannot end with.
func isTypeOperatorWord(w string) bool {
	switch w {
	case "keyof", "typeof", "infer", "new", "readonly", "unique", "asserts", "extends", "is":
		return true
	default:
		return false
	}
}
