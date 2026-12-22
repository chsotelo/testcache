package vitest

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/chsotelo/testcache/internal/config"
)

// DiscoverRequest configures test file discovery for Vitest runs and explain queries.
type DiscoverRequest struct {
	Env       *runEnv
	WorkDir   string
	Parsed    ParsedArgs
	AllowNode bool
}

// discoveredTarget is one (project, file) pair Vitest would run. ProjectName is empty when
// the config declares no projects, and the pair is then just the file.
type discoveredTarget struct {
	File        string
	ProjectName string
}

// DiscoveryResult partitions discovered targets by cacheability and exclusion reason.
type DiscoveryResult struct {
	Cacheable        []discoveredTarget
	ExcludedByTC     []discoveredTarget
	ExcludedByVitest []string
	MissingTargets   []string
	FromCache        bool
	Source           string
}

// DiscoverTargets resolves test files using Vitest's effective config (cached on disk)
// and applies positional filters and testcache.json exclude globs.
func DiscoverTargets(ctx context.Context, req DiscoverRequest) (DiscoveryResult, error) {
	disc, err := resolveTestList(ctx, req)
	if err != nil {
		return DiscoveryResult{}, err
	}
	res, err := partitionDiscoveredFiles(ctx, req, disc)
	if err != nil {
		return DiscoveryResult{}, err
	}
	if req.Parsed.Shard.active() {
		res = applyShard(res, req, disc.scope)
	}
	return res, nil
}

func partitionDiscoveredFiles(ctx context.Context, req DiscoverRequest, disc discoveredSet) (DiscoveryResult, error) {
	res := DiscoveryResult{FromCache: disc.fromCache, Source: disc.source}
	vitestSet := makeSet(filePaths(disc.items))
	var nonVitest []string
	for _, c := range disc.walked.candidates {
		if _, ok := vitestSet[c]; !ok {
			nonVitest = append(nonVitest, c)
		}
	}

	selected := disc.items
	if len(req.Parsed.Positionals) == 0 {
		res.ExcludedByVitest = nonVitest
	} else {
		var err error
		if selected, err = filterTargets(ctx, req, disc); err != nil {
			return DiscoveryResult{}, err
		}
		for _, c := range nonVitest {
			if matchesFilters(req.Env.proj.ProjectRoot, req.Env.proj.RunDir, c, req.Parsed.Positionals) {
				res.ExcludedByVitest = append(res.ExcludedByVitest, c)
			}
		}
		if len(selected) == 0 && len(res.ExcludedByVitest) == 0 {
			res.MissingTargets = findMissingFileArgs(req.WorkDir, req.Parsed.Positionals)
		}
	}

	filters := cliProjectFilters(req.Parsed)
	for _, it := range selected {
		if !projectSelected(filters, it.ProjectName) {
			continue
		}
		target := discoveredTarget(it)
		rel := relSlashPath(req.Env.proj.ProjectRoot, it.File)
		if config.IsExcluded(req.Env.cfg.Exclude, rel) {
			res.ExcludedByTC = append(res.ExcludedByTC, target)
		} else {
			res.Cacheable = append(res.Cacheable, target)
		}
	}
	return res, nil
}

func filePaths(items []listedFile) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.File
	}
	return out
}

func findMissingFileArgs(workDir string, positionals []string) []string {
	var missing []string
	for _, pos := range positionals {
		p := pos
		if !filepath.IsAbs(p) {
			p = filepath.Join(workDir, p)
		}
		if _, err := os.Stat(p); os.IsNotExist(err) {
			missing = append(missing, resolveRealPath(p))
		}
	}
	return missing
}

func isVitestFile(projRoot, absPath string) bool {
	rel := relSlashPath(projRoot, absPath)
	base, ok := trimJSExt(rel)
	if !ok {
		return false
	}
	if strings.HasSuffix(base, ".test") || strings.HasSuffix(base, ".spec") {
		return true
	}
	return strings.Contains("/"+rel, "/__tests__/")
}

func trimJSExt(p string) (string, bool) {
	for _, ext := range []string{".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs", ".mts", ".cts"} {
		if strings.HasSuffix(p, ext) {
			return strings.TrimSuffix(p, ext), true
		}
	}
	return p, false
}

func allFilesExist(files []string) bool {
	for _, f := range files {
		if !fileExists(f) {
			return false
		}
	}
	return true
}

func makeSet(items []string) map[string]struct{} {
	s := make(map[string]struct{}, len(items))
	for _, it := range items {
		s[it] = struct{}{}
	}
	return s
}

func writeHashField(h interface{ Write([]byte) (int, error) }, tag, val string) {
	fmt.Fprintf(h, "%s:%d:%s\n", tag, len(val), val)
}

func resolveRealPath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real
	}
	return abs
}

func relSlashPath(base, target string) string {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return filepath.ToSlash(target)
	}
	return filepath.ToSlash(rel)
}

func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}
