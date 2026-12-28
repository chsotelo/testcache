package vitest

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// inSourceMarker is what Vitest looks for in a file matching includeSource.
var inSourceMarker = []byte("import.meta.vitest")

// walkResult is what the walk of a project found.
type walkResult struct {
	// entries are the files that can change Vitest's test list, relative to the CLI root.
	entries []string
	// candidates are the files that look like tests, as absolute real paths.
	candidates []string
	// symlinked is set when any directory or file is reached through a link: Vitest filters
	// on the path through the link, tc stores the real one.
	symlinked bool
	// links are the symlinks met, as absolute paths: git may not track them, or there
	// may be no git.
	links []string
}

type treeWalker struct {
	projRoot string
	skipDir  string
	match    testMatcher
	visited  map[string]bool
	out      walkResult
}

// walkTree walks every directory Vitest may list a test from. Only node_modules and .git are
// skipped: an include pattern may name any other directory.
func walkTree(projRoot, skipDir string, roots []string, match testMatcher) walkResult {
	// A cache directory that holds the project cannot be skipped: the project is in it.
	if rel := relSlashPath(skipDir, resolveRealPath(projRoot)); rel != ".." && !strings.HasPrefix(rel, "../") {
		skipDir = ""
	}
	w := treeWalker{projRoot: projRoot, skipDir: skipDir, match: match, visited: map[string]bool{}}
	for _, root := range outermostDirs(append([]string{projRoot}, roots...)) {
		if info, err := os.Lstat(root); err == nil && info.Mode()&fs.ModeSymlink != 0 {
			w.out.symlinked = true
		}
		w.dir(root)
	}
	sort.Strings(w.out.entries)
	sort.Strings(w.out.candidates)
	return w.out
}

// outermostDirs drops the directories that lie inside another one of the list.
func outermostDirs(dirs []string) []string {
	clean := make([]string, len(dirs))
	for i, d := range dirs {
		clean[i] = filepath.Clean(d)
	}
	sort.Strings(clean)
	var out []string
	for _, d := range clean {
		inside := false
		for _, kept := range out {
			if d == kept || strings.HasPrefix(d, strings.TrimSuffix(kept, string(filepath.Separator))+string(filepath.Separator)) {
				inside = true
				break
			}
		}
		if !inside {
			out = append(out, d)
		}
	}
	return out
}

func (w *treeWalker) dir(dir string) {
	// A link may lead back to a directory above it: each real directory is read once.
	real := resolveRealPath(dir)
	if w.visited[real] || real == w.skipDir {
		return
	}
	w.visited[real] = true
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			w.out.entries = append(w.out.entries, "unreadable:"+relSlashPath(w.projRoot, dir))
		}
		return
	}
	for _, entry := range entries {
		p := filepath.Join(dir, entry.Name())
		name := entry.Name()
		if name == string(dirNodeModules) || name == ".git" {
			continue
		}
		isDir := entry.IsDir()
		if entry.Type()&fs.ModeSymlink != 0 {
			w.out.symlinked = true
			w.out.links = append(w.out.links, p)
			info, err := os.Stat(p)
			isDir = err == nil && info.IsDir()
		}
		switch {
		case isDir:
			w.dir(p)
		case strings.Contains(name, ".timestamp-") && strings.HasSuffix(name, ".mjs"):
			// Vite's transient copy of a config while it loads it.
		default:
			w.file(p)
		}
	}
}

func (w *treeWalker) file(p string) {
	rel := relSlashPath(w.projRoot, p)
	testLike := isVitestFile(w.projRoot, p)
	if testLike {
		w.out.candidates = append(w.out.candidates, resolveRealPath(p))
	}
	listed, inSource := w.match.classify(filepath.ToSlash(p))
	switch {
	case inSource:
		// Vitest lists a file matching includeSource only when its content says so.
		data, err := os.ReadFile(p)
		if err == nil && bytes.Contains(data, inSourceMarker) {
			w.out.entries = append(w.out.entries, "src:"+rel)
		} else if listed {
			w.out.entries = append(w.out.entries, rel)
		}
	case listed || testLike:
		w.out.entries = append(w.out.entries, rel)
	}
}
