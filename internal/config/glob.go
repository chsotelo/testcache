package config

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// MatchGlob reports whether relPath (slash-separated or OS path) matches pattern.
// Supports '*', '?', '[...]', '{a,b}' and '**' path segments. A malformed pattern matches
// nothing; validateGlobs rejects one when the config is read.
func MatchGlob(pattern, relPath string) bool {
	alternatives, err := expandBraces(pattern)
	if err != nil {
		return false
	}
	p := filepath.ToSlash(strings.TrimPrefix(relPath, "./"))
	pathParts := strings.Split(p, "/")
	for _, alt := range alternatives {
		pat := filepath.ToSlash(strings.TrimPrefix(alt, "./"))
		if pat != "" && matchSegments(strings.Split(pat, "/"), pathParts) {
			return true
		}
	}
	return false
}

// validateGlobs reports the first pattern that cannot match anything because it is malformed.
func validateGlobs(patterns []string) error {
	for _, pattern := range patterns {
		alternatives, err := expandBraces(pattern)
		if err != nil {
			return fmt.Errorf("%q: %w", pattern, err)
		}
		for _, alt := range alternatives {
			for _, segment := range strings.Split(filepath.ToSlash(alt), "/") {
				if _, err := filepath.Match(segment, ""); err != nil {
					return fmt.Errorf("%q: %w", pattern, err)
				}
			}
		}
	}
	return nil
}

// maxBraceAlternatives bounds what one pattern may expand to.
const maxBraceAlternatives = 1024

var errBraces = errors.New("unbalanced or oversized {...} group")

// expandBraces turns "a.{ts,js}" into "a.ts" and "a.js", innermost groups included. A group
// without a comma is literal text, as it is for Vitest.
func expandBraces(pattern string) ([]string, error) {
	open, depth, commas := -1, 0, []int(nil)
	for i := 0; i < len(pattern); i++ {
		switch pattern[i] {
		case '\\':
			i++
		case '{':
			if depth == 0 {
				open, commas = i, nil
			}
			depth++
		case ',':
			if depth == 1 {
				commas = append(commas, i)
			}
		case '}':
			if depth == 0 {
				return nil, errBraces
			}
			depth--
			if depth == 0 && len(commas) > 0 {
				return expandGroup(pattern, open, append(commas, i))
			}
		}
	}
	if depth != 0 {
		return nil, errBraces
	}
	return []string{pattern}, nil
}

// expandGroup expands the group opening at open whose alternatives end at the given offsets.
func expandGroup(pattern string, open int, ends []int) ([]string, error) {
	prefix, suffix := pattern[:open], pattern[ends[len(ends)-1]+1:]
	var out []string
	start := open + 1
	for _, end := range ends {
		expanded, err := expandBraces(prefix + pattern[start:end] + suffix)
		if err != nil {
			return nil, err
		}
		out = append(out, expanded...)
		if len(out) > maxBraceAlternatives {
			return nil, errBraces
		}
		start = end + 1
	}
	return out, nil
}

func matchSegments(pat, path []string) bool {
	if len(pat) == 0 {
		return len(path) == 0
	}
	if pat[0] == "**" {
		for i := 0; i <= len(path); i++ {
			if matchSegments(pat[1:], path[i:]) {
				return true
			}
		}
		return false
	}
	if len(path) == 0 {
		return false
	}
	ok, err := filepath.Match(pat[0], path[0])
	if err != nil || !ok {
		return false
	}
	return matchSegments(pat[1:], path[1:])
}

// IsExcluded reports whether relPath matches any of the exclude glob patterns.
func IsExcluded(patterns []string, relPath string) bool {
	for _, pat := range patterns {
		if MatchGlob(pat, relPath) {
			return true
		}
	}
	return false
}
