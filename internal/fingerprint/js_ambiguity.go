package fingerprint

import "bytes"

// The lexer has no parser behind it, so in a few positions it cannot know whether "/" starts
// a regular expression or divides, or whether "<" opens a JSX element or compares. Reading
// one as the other can turn code into a "comment" that is then dropped from the hash. In
// those positions the file is hashed as written instead, unless both readings keep the same
// bytes.

// isContextualKeyword reports words that are a keyword or a plain name depending on where
// they stand.
func isContextualKeyword(word string) bool {
	return word == "of" || word == "yield" || word == "await"
}

func (l *jsLexer) inForHeader() bool {
	return len(l.stack) > 0 && l.stack[len(l.stack)-1].isFor
}

// unsettled reports that the previous token does not tell what may follow: either it is one
// of those marked with doubt, or it ends a value and a line break follows, where automatic
// semicolon insertion may have started a new statement.
func (l *jsLexer) unsettled() bool {
	return l.doubt || (l.prevTok == tokExprEnd && l.trivia.hasNewline)
}

// ambiguousSlash reports a "/" whose two readings would not keep the same bytes.
func (l *jsLexer) ambiguousSlash() bool {
	if !l.unsettled() {
		return false
	}
	if _, ok := scanJSRegex(l.src, l.pos); !ok {
		return false
	}
	rest := l.src[l.pos+1 : scanLineEnd(l.src, l.pos+1)]
	return bytes.Contains(rest, []byte("//")) || bytes.Contains(rest, []byte("/*")) ||
		bytes.ContainsAny(rest, "'\"`{}()[]<\\")
}

// stepLessThan handles a "<" that may open a JSX element, and reports whether it consumed it
// or gave up on the file.
func (l *jsLexer) stepLessThan() bool {
	if l.prevTok != tokExprEnd {
		return l.stepMaybeJSX()
	}
	if l.unsettled() && l.pos+1 < len(l.src) && (l.src[l.pos+1] == '>' || isJSXIdentStart(l.src, l.pos+1)) {
		l.fail("cannot tell a jsx element from a comparison")
		return true
	}
	return false
}

// rejectUnsupported gives up on syntax the lexer does not model: a "#!" that is not the
// first bytes of the file, which is a syntax error Node reports, and the HTML-like comments
// of classic scripts.
func (l *jsLexer) rejectUnsupported(b byte) bool {
	rest := l.src[l.pos:]
	switch {
	case b == '#' && bytes.HasPrefix(rest, []byte("#!")):
		l.fail("hashbang after the start of the file")
	case b == '<' && bytes.HasPrefix(rest, []byte("<!--")):
		l.fail("html-like comment")
	case b == '-' && bytes.HasPrefix(rest, []byte("-->")) && (l.trivia.hasNewline || !l.trivia.hasTokenPrev):
		l.fail("html-like comment")
	default:
		return false
	}
	return true
}
