package vitest

import (
	"path"
	"path/filepath"
	"strings"
)

// matchesFilters is Vitest's filterFiles: a file is kept when its path from the project's
// dir contains a filter, as written or resolved from the directory Vitest runs in, or when an
// absolute filter is a prefix of its path.
func matchesFilters(dir, runDir, file string, filters []string) bool {
	testFile := strings.ToLower(relSlashPath(dir, file))
	for _, filter := range filters {
		f := normalizeFilter(filter)
		if filepath.IsAbs(f) && strings.HasPrefix(file, f) {
			return true
		}
		abs := f
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(runDir, f)
		}
		rel := relSlashPath(dir, abs)
		if rel == "." {
			rel = ""
		}
		if strings.HasSuffix(f, "/") {
			rel += "/"
		}
		if strings.Contains(testFile, strings.ToLower(f)) || strings.Contains(testFile, strings.ToLower(rel)) {
			return true
		}
	}
	return false
}

// normalizeFilter is the path normalization Vitest's CLI applies to each filter.
func normalizeFilter(filter string) string {
	clean := path.Clean(filepath.ToSlash(filter))
	if strings.HasSuffix(filter, "/") && !strings.HasSuffix(clean, "/") {
		clean += "/"
	}
	return clean
}

// filterListed applies the filters to a full test list. ok is false when the scope does not
// say which dir a pair is relative to.
func filterListed(env *runEnv, scope *discoveryScope, items []listedFile, filters []string) (out []listedFile, ok bool) {
	for _, it := range items {
		project, found := scope.project(it.ProjectName)
		if !found {
			if scope == nil || it.ProjectName != "" || len(scope.Projects) != 1 {
				return nil, false
			}
			project = scope.Projects[0]
		}
		if matchesFilters(joinRepoPath(env.proj.RepoRoot, project.dir()), env.proj.RunDir, it.File, filters) {
			out = append(out, it)
		}
	}
	return out, true
}
