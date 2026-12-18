package vitest

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// tsProgram is the program tsc recorded in its build info: the dependency graph tsc itself
// trusts to decide which files to check again.
type tsProgram struct {
	tsVersion string   // the TypeScript that wrote the build info
	files     []string // absolute, symlinks resolved
	versions  []string // sha256 of each file's text, as tsc read it
	global    []bool   // the file affects the global scope, so every file depends on it
	refs      [][]int  // the files each file references (imports, type references)
	root      []bool   // the file is one of the program's roots (its include/files)
	index     map[string]int
}

type rawBuildInfo struct {
	Version string `json:"version"`
	// Program holds the fields below in the build info of TypeScript before 5.6.
	Program *rawProgram `json:"program"`
	rawProgram
}

type rawProgram struct {
	FileNames     []string          `json:"fileNames"`
	FileInfos     []json.RawMessage `json:"fileInfos"`
	FileIdsList   [][]int           `json:"fileIdsList"`
	ReferencedMap [][]int           `json:"referencedMap"`
	Root          []json.RawMessage `json:"root"`
}

type rawFileInfo struct {
	Version            string `json:"version"`
	AffectsGlobalScope bool   `json:"affectsGlobalScope"`
}

// readTsBuildInfo parses the build info tsc wrote at path. Any field it does not understand
// is an error: a type test is then not cached, never keyed on a guess.
func readTsBuildInfo(path string) (tsProgram, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return tsProgram{}, fmt.Errorf("read %s: %w", path, err)
	}
	var raw rawBuildInfo
	if err := json.Unmarshal(data, &raw); err != nil {
		return tsProgram{}, fmt.Errorf("parse %s: %w", path, err)
	}
	rp := raw.rawProgram
	if raw.Program != nil {
		rp = *raw.Program
	}
	prog, err := buildTsProgram(filepath.Dir(path), rp)
	prog.tsVersion = raw.Version
	return prog, err
}

func buildTsProgram(dir string, rp rawProgram) (tsProgram, error) {
	n := len(rp.FileNames)
	if n == 0 || len(rp.FileInfos) != n {
		return tsProgram{}, fmt.Errorf("unexpected layout: %d file names, %d file infos", n, len(rp.FileInfos))
	}
	p := tsProgram{
		files: make([]string, n), versions: make([]string, n), global: make([]bool, n),
		refs: make([][]int, n), root: make([]bool, n), index: make(map[string]int, n),
	}
	for i, name := range rp.FileNames {
		abs := resolveRealPath(filepath.Join(dir, filepath.FromSlash(name)))
		p.files[i] = abs
		p.index[abs] = i
		info, err := parseFileInfo(rp.FileInfos[i])
		if err != nil {
			return tsProgram{}, fmt.Errorf("file info of %s: %w", name, err)
		}
		p.versions[i], p.global[i] = info.Version, info.AffectsGlobalScope
	}
	if err := p.readReferences(rp); err != nil {
		return tsProgram{}, err
	}
	return p, p.readRoots(rp.Root)
}

// parseFileInfo reads one file info: its version alone, or an object that has it.
func parseFileInfo(raw json.RawMessage) (rawFileInfo, error) {
	var info rawFileInfo
	if err := json.Unmarshal(raw, &info.Version); err == nil {
		return info, checkVersion(info.Version)
	}
	if err := json.Unmarshal(raw, &info); err != nil {
		return info, err
	}
	return info, checkVersion(info.Version)
}

func checkVersion(v string) error {
	if v == "" {
		return errors.New("no version")
	}
	return nil
}

// readReferences turns the 1-based [file, list] pairs of referencedMap into lists of files.
func (p *tsProgram) readReferences(rp rawProgram) error {
	n := len(p.files)
	for _, pair := range rp.ReferencedMap {
		if len(pair) != 2 || pair[0] < 1 || pair[0] > n || pair[1] < 1 || pair[1] > len(rp.FileIdsList) {
			return fmt.Errorf("unexpected referencedMap entry %v", pair)
		}
		for _, id := range rp.FileIdsList[pair[1]-1] {
			if id < 1 || id > n {
				return fmt.Errorf("referencedMap names file %d of %d", id, n)
			}
			p.refs[pair[0]-1] = append(p.refs[pair[0]-1], id-1)
		}
	}
	return nil
}

// readRoots marks the root files: a 1-based id, or a [first, last] range of ids.
func (p *tsProgram) readRoots(roots []json.RawMessage) error {
	n := len(p.files)
	mark := func(first, last int) error {
		if first < 1 || last > n || first > last {
			return fmt.Errorf("unexpected root %d..%d of %d files", first, last, n)
		}
		for id := first; id <= last; id++ {
			p.root[id-1] = true
		}
		return nil
	}
	for _, raw := range roots {
		var id int
		if json.Unmarshal(raw, &id) == nil {
			if err := mark(id, id); err != nil {
				return err
			}
			continue
		}
		var span []int
		if err := json.Unmarshal(raw, &span); err != nil || len(span) != 2 {
			return fmt.Errorf("unexpected root entry %s", raw)
		}
		if err := mark(span[0], span[1]); err != nil {
			return err
		}
	}
	return nil
}

// closure is the file at idx, every file it reaches through references, and every file that
// affects the global scope.
func (p *tsProgram) closure(idx int) []string {
	seen := make([]bool, len(p.files))
	stack := []int{idx}
	seen[idx] = true
	for i, g := range p.global {
		if g && !seen[i] {
			seen[i] = true
			stack = append(stack, i)
		}
	}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, next := range p.refs[cur] {
			if !seen[next] {
				seen[next] = true
				stack = append(stack, next)
			}
		}
	}
	var out []string
	for i, ok := range seen {
		if ok {
			out = append(out, p.files[i])
		}
	}
	return out
}

// sha256HexLen is the length of the versions TypeScript 5 and 6 record: the sha256 of a file.
const sha256HexLen = 64

// unreadableVersions reports whether a file of the project has a version that is not a
// sha256, as TypeScript 7 records them: tc cannot then check the build info against the disk.
func (p *tsProgram) unreadableVersions() bool {
	for i, f := range p.files {
		if hasPathSegment(f, string(dirNodeModules)) {
			continue
		}
		if v := p.versions[i]; len(v) != sha256HexLen || strings.Trim(v, "0123456789abcdef") != "" {
			return true
		}
	}
	return false
}

// mismatchOnDisk returns the first file of the project (outside node_modules) whose contents
// are not the ones tsc checked: the build info is then from another run or another program.
func (p *tsProgram) mismatchOnDisk() (string, error) {
	for i, f := range p.files {
		if hasPathSegment(f, string(dirNodeModules)) {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			return f, err
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != p.versions[i] {
			return f, nil
		}
	}
	return "", nil
}

// typescriptPackage is the package.json of the TypeScript whose lib files the program uses.
func (p *tsProgram) typescriptPackage() string {
	marker := string(filepath.Separator) + filepath.Join("typescript", "lib") + string(filepath.Separator)
	for _, f := range p.files {
		if strings.Contains(f, marker) && strings.HasPrefix(filepath.Base(f), "lib.") {
			return filepath.Join(filepath.Dir(filepath.Dir(f)), string(manifestPkgJSON))
		}
	}
	return ""
}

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
	inString, escaped := false, false
	for i := 0; i < len(src); i++ {
		c := src[i]
		switch {
		case inString:
			out.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
		case c == '"':
			inString = true
			out.WriteByte(c)
		case c == '/' && i+1 < len(src) && src[i+1] == '/':
			for i < len(src) && src[i] != '\n' {
				i++
			}
			out.WriteByte('\n')
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			end := bytes.Index(src[i+2:], []byte("*/"))
			if end < 0 {
				i = len(src)
			} else {
				i += end + 3
			}
			out.WriteByte(' ')
		default:
			out.WriteByte(c)
		}
	}
	return dropTrailingCommas(out.Bytes())
}

// dropTrailingCommas removes a comma that only whitespace separates from a closing bracket.
// It runs after comments are gone; a comma inside a string is never followed by one.
func dropTrailingCommas(src []byte) []byte {
	out := make([]byte, 0, len(src))
	inString, escaped := false, false
	for i := range src {
		c := src[i]
		if inString {
			out = append(out, c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
		}
		if c == ',' {
			j := i + 1
			for j < len(src) && (src[j] == ' ' || src[j] == '\t' || src[j] == '\n' || src[j] == '\r') {
				j++
			}
			if j < len(src) && (src[j] == '}' || src[j] == ']') {
				continue
			}
		}
		out = append(out, c)
	}
	return out
}
