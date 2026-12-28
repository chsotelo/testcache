package config

import (
	"fmt"
	"path/filepath"
	"strings"
)

// A testcache.json inside a checkout arrives with a clone, so it is not trusted with anything
// that reaches the machine beyond what running the repository's tests already does.

// dropUserOnlySettings removes what only the user config may set.
func dropUserOnlySettings(path string, c *rawConfig) {
	if c.AlertCommand == nil {
		return
	}
	c.AlertCommand = nil
	c.warnings = append(c.warnings, fmt.Sprintf("%s: alertCommand is ignored: it runs a shell command, so only the user config may set it", path))
}

// repoTrackJSON expands the trackJson patterns of a repository's config file, leaving out
// every file whose real path is outside the repository.
func repoTrackJSON(path, root string, patterns []string) (files, warnings []string, err error) {
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	for _, pattern := range patterns {
		matches, err := expandTrackJSON(filepath.Dir(path), []string{pattern})
		if err != nil {
			return nil, nil, err
		}
		var outside []string
		for _, m := range matches {
			if isInside(root, m) {
				files = append(files, m)
			} else {
				outside = append(outside, m)
			}
		}
		if len(outside) > 0 {
			warnings = append(warnings, fmt.Sprintf("%s: trackJson %q: %d file(s) outside the repository are ignored, such as %s",
				path, pattern, len(outside), outside[0]))
		}
	}
	return files, warnings, nil
}

func isInside(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
