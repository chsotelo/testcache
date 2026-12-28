package fingerprint

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// A recorded dependency says what a test learnt about a path, because that decides what has to
// stay the same. A plain one is a module or an existence check: its content, normalized when it
// is source code. The others end in a mark; no file name can contain a NUL.
const (
	// linkDepMark: where a path leads once its symlinks are followed.
	linkDepMark = "\x00link"
	// modeDepMark: the type and permission bits of an entry.
	modeDepMark = "\x00mode"
	// treeDepMark: the entries of a directory and of everything below it.
	treeDepMark = "\x00tree"
	// shadowDepMark: a file that could be resolved instead of a module the test ran.
	shadowDepMark = "\x00res"
	// manifestDepMark: the fields of a package.json that decide how imports resolve.
	manifestDepMark = "\x00pkg"
	// loadDepMark: what runs when a module is merely loaded (see loadshape.go).
	loadDepMark = "\x00load"
	// loadSetDepMark: the modules a test loaded without using. The path is the id of a
	// stored list, which only the cache layer can read.
	loadSetDepMark = "\x00loads"
)

// DepKind is what a dependency stands for.
type DepKind string

// The kinds of dependency a path can carry, besides the reads of a JSON file.
const (
	DepPlain    DepKind = ""
	DepRaw      DepKind = rawDepMark
	DepLink     DepKind = linkDepMark
	DepMode     DepKind = modeDepMark
	DepTree     DepKind = treeDepMark
	DepShadow   DepKind = shadowDepMark
	DepManifest DepKind = manifestDepMark
	DepLoad     DepKind = loadDepMark
	DepLoadSet  DepKind = loadSetDepMark
)

// JoinDep marks a path with the kind of dependency on it.
func JoinDep(path string, kind DepKind) string {
	return path + string(kind)
}

// SplitDep returns the path behind a dependency and its kind. The reads of a JSON file are
// told apart by SplitJSONReads, and are plain here.
func SplitDep(dep string) (string, DepKind) {
	for _, kind := range []DepKind{DepRaw, DepLink, DepMode, DepTree, DepShadow, DepManifest, DepLoad, DepLoadSet} {
		if p, ok := strings.CutSuffix(dep, string(kind)); ok {
			return p, kind
		}
	}
	return dep, DepPlain
}

// HashRecordedDep hashes one recorded dependency, a slash path relative to the repository root
// with its mark.
func (h *Hasher) HashRecordedDep(dep string) (string, error) {
	rel, kind := SplitDep(dep)
	if kind == DepPlain {
		p, reads, partial := SplitJSONReads(dep)
		abs := filepath.Join(h.repoRoot, filepath.FromSlash(p))
		if partial {
			return h.HashJSONReads(abs, reads)
		}
		return h.HashDependency(abs)
	}
	abs := filepath.Join(h.repoRoot, filepath.FromSlash(rel))
	switch kind {
	case DepLink:
		return h.hashLink(abs)
	case DepMode:
		return hashMode(abs)
	case DepTree:
		return hashTree(abs)
	case DepManifest:
		return h.hashManifest(abs)
	case DepLoad:
		return h.HashLoad(abs)
	case DepLoadSet:
		return "", fmt.Errorf("the list of loaded modules %s must be expanded first", rel)
	default:
		return h.HashFile(abs)
	}
}

// relativeToRepo names a target the same way in every checkout. A target outside the
// repository keeps its absolute path.
func (h *Hasher) relativeToRepo(target string) string {
	root := h.repoRoot
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.ToSlash(target)
	}
	return filepath.ToSlash(rel)
}

func (h *Hasher) hashLink(abs string) (string, error) {
	text := ""
	if info, err := os.Lstat(abs); err == nil && info.Mode()&os.ModeSymlink != 0 {
		if target, err := os.Readlink(abs); err == nil && !filepath.IsAbs(target) {
			text = filepath.ToSlash(target)
		}
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		if isAbsent(err) {
			return string(hashMissing) + ":" + text, nil
		}
		return "", fmt.Errorf("resolve %s: %w", abs, err)
	}
	return "link:" + h.relativeToRepo(real) + "\x00" + text, nil
}

func entryType(mode fs.FileMode) string {
	switch {
	case mode.IsDir():
		return "dir"
	case mode&fs.ModeSymlink != 0:
		return "link"
	case mode.IsRegular():
		return "file"
	default:
		return "other"
	}
}

// hashMode covers what stat, lstat and access answer beyond content: a link is described by
// itself and by what it leads to. Only the execute bits of the permissions are kept, as git
// does: the others depend on the umask of each checkout.
func hashMode(abs string) (string, error) {
	info, err := os.Lstat(abs)
	if err != nil {
		if isAbsent(err) {
			return string(hashMissing), nil
		}
		return "", fmt.Errorf("lstat %s: %w", abs, err)
	}
	describe := func(info os.FileInfo) string {
		perm := info.Mode().Perm()
		return fmt.Sprintf("%s:x%03o:r%t:w%t", entryType(info.Mode()), perm&0o111, perm&0o400 != 0, perm&0o200 != 0)
	}
	out := "mode:" + describe(info)
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Stat(abs)
		switch {
		case err == nil:
			out += ">" + describe(target)
		case isAbsent(err):
			out += ">" + string(hashMissing)
		default:
			return "", fmt.Errorf("stat %s: %w", abs, err)
		}
	}
	return out, nil
}

// hashTree hashes the names and types of everything below a directory. What is inside .git and
// node_modules is left out: the first changes with every git command, the second is pinned by
// the lockfile.
func hashTree(abs string) (string, error) {
	root := abs
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		root = real
	}
	sum := sha256.New()
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == root {
			writeField(sum, "root", entryType(d.Type()))
			return nil
		}
		if d.Name() == string(dirGit) {
			return skipDirectory(d)
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		writeField(sum, "entry", filepath.ToSlash(rel)+"\x00"+entryType(d.Type()))
		if d.Name() == string(dirNodeModules) {
			return skipDirectory(d)
		}
		return nil
	})
	if err != nil {
		if isAbsent(err) {
			return string(hashMissing), nil
		}
		return "", fmt.Errorf("walk %s: %w", abs, err)
	}
	return "tree:" + hex.EncodeToString(sum.Sum(nil)), nil
}

func skipDirectory(d fs.DirEntry) error {
	if d.IsDir() {
		return fs.SkipDir
	}
	return nil
}

// manifestResolutionFields are the fields of a package.json that decide which file an import
// gets, or whether it is kept.
func manifestResolutionFields() []string {
	return []string{"name", "type", "main", "module", "browser", "exports", "imports", "sideEffects"}
}

// hashManifest hashes those fields as written: the order of the conditions in "exports" counts.
func (h *Hasher) hashManifest(abs string) (string, error) {
	data, err := os.ReadFile(abs)
	if err != nil {
		if isAbsent(err) {
			return string(hashMissing), nil
		}
		return "", fmt.Errorf("read %s: %w", abs, err)
	}
	var manifest map[string]json.RawMessage
	if json.Unmarshal(data, &manifest) != nil {
		return h.HashFile(abs)
	}
	sum := sha256.New()
	for _, field := range manifestResolutionFields() {
		raw, ok := manifest[field]
		if !ok {
			continue
		}
		var compact bytes.Buffer
		if err := json.Compact(&compact, raw); err != nil {
			return h.HashFile(abs)
		}
		writeField(sum, field, compact.String())
	}
	return "pkg:" + hex.EncodeToString(sum.Sum(nil)), nil
}

// TrackedLinks returns the symlinks git tracks, as slash paths relative to the repository
// root, sorted.
func (h *Hasher) TrackedLinks() []string {
	if h.git == nil {
		return nil
	}
	return h.git.TrackedLinks
}

// parseTrackedLinks reads the symlinks (mode 120000) out of `git ls-files -s [-v] -z` output.
func parseTrackedLinks(data []byte) []string {
	var out []string
	for rec := range bytes.SplitSeq(data, []byte{0}) {
		before, after, ok := bytes.Cut(rec, []byte{'\t'})
		if !ok {
			continue
		}
		// With -v a one-letter tag comes before the mode.
		meta := strings.Fields(string(before))
		if len(meta) == 4 {
			meta = meta[1:]
		}
		if len(meta) > 0 && meta[0] == "120000" {
			out = append(out, filepath.ToSlash(string(after)))
		}
	}
	sort.Strings(out)
	return out
}
