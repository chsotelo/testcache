package vitest

import (
	"path"
	"regexp"
	"strings"
)

// globPrefix splits a glob into the directory named before its first magic character and the
// rest, resolved against base (a slash path). Only the pattern is read as a glob: a base such
// as "app/(group)" is a literal directory.
func globPrefix(base, pattern string) (dir, rest string) {
	if !path.IsAbs(pattern) {
		pattern = strings.TrimPrefix(pattern, "./")
	}
	segments := strings.Split(pattern, "/")
	i := 0
	for i < len(segments)-1 && !strings.ContainsAny(segments[i], "*?[{(") {
		i++
	}
	static := strings.Join(segments[:i], "/")
	if path.IsAbs(pattern) {
		return path.Clean("/" + static), strings.Join(segments[i:], "/")
	}
	return path.Join(base, static), strings.Join(segments[i:], "/")
}

// compileGlob turns a picomatch pattern, resolved against base, into a matcher of absolute
// slash paths. It may match more than Vitest does, never less: syntax it does not translate
// matches everything below the pattern's directory.
func compileGlob(base, pattern string) *regexp.Regexp {
	dir, rest := globPrefix(base, strings.TrimPrefix(pattern, "!"))
	prefix := "(?i)^" + regexp.QuoteMeta(strings.TrimSuffix(dir, "/")) + "/"
	if body, ok := translateGlob(rest); ok {
		if re, err := regexp.Compile(prefix + body + "$"); err == nil {
			return re
		}
	}
	return regexp.MustCompile(prefix)
}

// translateGlob translates "**", "*", "?", "{a,b}", "[ab]" and the extglobs ?( *( +( @(.
func translateGlob(glob string) (string, bool) {
	var out strings.Builder
	// closers holds what each open group or brace ends with.
	var closers []string
	for i := 0; i < len(glob); i++ {
		c := glob[i]
		extglob := i+1 < len(glob) && glob[i+1] == '('
		switch {
		case extglob && strings.IndexByte("?*+@", c) >= 0:
			closers = append(closers, ")"+strings.TrimPrefix(string(c), "@"))
			out.WriteString("(?:")
			i++
		case c == '!' && extglob, c == '(', c == '\\':
			return "", false
		case c == '*' && strings.HasPrefix(glob[i:], "**/"):
			out.WriteString("(?:.*/)?")
			i += 2
		case c == '*' && strings.HasPrefix(glob[i:], "**"):
			out.WriteString(".*")
			i++
		case c == '*':
			out.WriteString("[^/]*")
		case c == '?':
			out.WriteString("[^/]")
		case c == '{':
			closers = append(closers, ")")
			out.WriteString("(?:")
		case (c == '}' || c == ')') && len(closers) > 0:
			out.WriteString(closers[len(closers)-1])
			closers = closers[:len(closers)-1]
		case (c == ',' || c == '|') && len(closers) > 0:
			out.WriteByte('|')
		case c == '.' && strings.HasPrefix(glob[i:], "..") && len(closers) > 0:
			return "", false
		case c == '[':
			end := strings.IndexByte(glob[i+1:], ']')
			if end < 0 || strings.HasPrefix(glob[i+1:], "[") {
				return "", false
			}
			class := glob[i+1 : i+1+end]
			if rest, negated := strings.CutPrefix(class, "!"); negated {
				class = "^" + rest
			}
			out.WriteString("[" + class + "]")
			i += end + 1
		default:
			out.WriteString(regexp.QuoteMeta(string([]byte{c})))
		}
	}
	return out.String(), len(closers) == 0
}
