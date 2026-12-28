package vitest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// The tsconfig files a type test depends on, extends included.

const (
	tsconfigName     = "tsconfig.json"
	maxTsconfigChain = 32
)

// tsconfigInputs returns the tsconfig files that decide the program: the one tsc uses, every
// file it extends, and, when tsc looks it up from root, the places where a nearer
// tsconfig.json would take its place (hashed as missing until one appears).
func tsconfigInputs(root, explicit, repoRoot string) ([]string, error) {
	var out []string
	start := explicit
	if start == "" {
		for _, dir := range ancestorDirs(root, repoRoot) {
			cand := filepath.Join(dir, tsconfigName)
			out = append(out, cand)
			if fileExists(cand) {
				start = cand
				break
			}
		}
		if start == "" {
			return nil, errors.New("no tsconfig.json between the project root and the repository root")
		}
		out = out[:len(out)-1]
	}
	seen := make(map[string]bool)
	queue := []string{resolveRealPath(start)}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if seen[cur] {
			continue
		}
		if seen[cur] = true; len(seen) > maxTsconfigChain {
			return nil, fmt.Errorf("more than %d tsconfig files extend each other", maxTsconfigChain)
		}
		out = append(out, cur)
		extends, err := readTsconfigExtends(cur)
		if err != nil {
			return nil, err
		}
		for _, spec := range extends {
			next, err := resolveTsconfigExtends(filepath.Dir(cur), spec, repoRoot)
			if err != nil {
				return nil, fmt.Errorf("%s extends %q: %w", relSlashPath(repoRoot, cur), spec, err)
			}
			queue = append(queue, next)
		}
	}
	return out, nil
}

// readTsconfigExtends reads the "extends" of a tsconfig file: one specifier or a list.
func readTsconfigExtends(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var cfg struct {
		Extends json.RawMessage `json:"extends"`
	}
	if err := json.Unmarshal(stripJSONC(data), &cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if len(cfg.Extends) == 0 || string(cfg.Extends) == "null" {
		return nil, nil
	}
	var one string
	if json.Unmarshal(cfg.Extends, &one) == nil {
		return []string{one}, nil
	}
	var many []string
	if err := json.Unmarshal(cfg.Extends, &many); err != nil {
		return nil, fmt.Errorf("parse extends of %s: %w", path, err)
	}
	return many, nil
}

// resolveTsconfigExtends finds the file an "extends" names: a path, or a package in a
// node_modules directory between dir and the repository root.
func resolveTsconfigExtends(dir, spec, repoRoot string) (string, error) {
	if filepath.IsAbs(spec) || strings.HasPrefix(spec, "./") || strings.HasPrefix(spec, "../") || spec == "." || spec == ".." {
		base := spec
		if !filepath.IsAbs(base) {
			base = filepath.Join(dir, filepath.FromSlash(spec))
		}
		if found := firstExistingFile(base, base+".json"); found != "" {
			return resolveRealPath(found), nil
		}
		return "", errors.New("no such file")
	}
	for _, d := range ancestorDirs(dir, repoRoot) {
		base := filepath.Join(d, string(dirNodeModules), filepath.FromSlash(spec))
		if found := firstExistingFile(base, base+".json", filepath.Join(base, tsconfigName)); found != "" {
			return resolveRealPath(found), nil
		}
	}
	return "", errors.New("not found in any node_modules up to the repository root")
}

// stripJSONC removes the comments and trailing commas tsconfig files may have.
func stripJSONC(src []byte) []byte {
	var out bytes.Buffer
	for i := 0; i < len(src); i++ {
		switch {
		case src[i] == '"':
			end := jsonStringEnd(src, i)
			out.Write(src[i:end])
			i = end - 1
		case bytes.HasPrefix(src[i:], []byte("//")):
			for i < len(src) && src[i] != '\n' {
				i++
			}
			out.WriteByte('\n')
		case bytes.HasPrefix(src[i:], []byte("/*")):
			i = blockCommentEnd(src, i)
			out.WriteByte(' ')
		default:
			out.WriteByte(src[i])
		}
	}
	return dropTrailingCommas(out.Bytes())
}

// jsonStringEnd is the index after the string that starts at src[start], or len(src).
func jsonStringEnd(src []byte, start int) int {
	for i := start + 1; i < len(src); i++ {
		switch src[i] {
		case '\\':
			i++
		case '"':
			return i + 1
		}
	}
	return len(src)
}

// blockCommentEnd is the index of the last byte of the comment that starts at src[start].
func blockCommentEnd(src []byte, start int) int {
	end := bytes.Index(src[start+2:], []byte("*/"))
	if end < 0 {
		return len(src)
	}
	return start + end + 3
}

// dropTrailingCommas removes a comma that only whitespace separates from a closing bracket.
// It runs after comments are gone; a comma inside a string is never followed by one.
func dropTrailingCommas(src []byte) []byte {
	out := make([]byte, 0, len(src))
	for i := 0; i < len(src); i++ {
		if src[i] == '"' {
			end := jsonStringEnd(src, i)
			out = append(out, src[i:end]...)
			i = end - 1
			continue
		}
		if src[i] == ',' && closesNext(src[i+1:]) {
			continue
		}
		out = append(out, src[i])
	}
	return out
}

func closesNext(rest []byte) bool {
	rest = bytes.TrimLeft(rest, " \t\n\r")
	return len(rest) > 0 && (rest[0] == '}' || rest[0] == ']')
}
