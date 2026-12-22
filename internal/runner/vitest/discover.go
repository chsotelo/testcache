package vitest

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/chsotelo/testcache/internal/cache"
	"github.com/chsotelo/testcache/internal/fingerprint"
	"github.com/chsotelo/testcache/internal/runner"
)

type toolingIdentifier string

const (
	pkgVitest       toolingIdentifier = "vitest"
	pkgVite         toolingIdentifier = "vite"
	dirNodeModules  toolingIdentifier = "node_modules"
	dirDist         toolingIdentifier = "dist"
	manifestPkgJSON toolingIdentifier = "package.json"
)

// ProjectInfo describes the resolved Vitest project environment.
type ProjectInfo struct {
	ProjectRoot   string
	RepoRoot      string
	VitestBin     string
	VitestVersion string
	// VitestPkgDir is the vitest package, where Vitest has tsc write its build info.
	VitestPkgDir      string
	ViteEntry         string
	VitestConfigEntry string
	BaseConfigFile    string
	// ConfigMissing is set when --config names no file: Vitest resolves or reports it itself.
	ConfigMissing bool
	// RunDir is the directory Vitest runs in: the caller's, as without tc.
	RunDir string
	// LinkedDirs is set when --root goes through a symlink, so the paths Vitest filters on
	// are not the real ones.
	LinkedDirs   bool
	ProjectFiles []cache.DepHash
}

type toolingResolution struct {
	vitestBin         string
	vitestVersion     string
	vitestPkgDir      string
	viteEntry         string
	vitestConfigEntry string
}

// InspectProject resolves project/repo paths and the Vitest binary/version. ProjectFiles is
// filled in afterwards by collectProjectFiles, once the hasher is configured.
func InspectProject(workDir string, parsed ParsedArgs) (ProjectInfo, error) {
	projRoot := workDir
	if parsed.RootDir != "" {
		if filepath.IsAbs(parsed.RootDir) {
			projRoot = parsed.RootDir
		} else {
			projRoot = filepath.Join(workDir, parsed.RootDir)
		}
	}
	linked := resolveRealPath(projRoot) != filepath.Clean(projRoot) && parsed.RootDir != ""
	projRoot = resolveRealPath(projRoot)
	repoRoot := fingerprint.FindRepoRoot(projRoot)

	tools, err := resolveVitestTooling(projRoot, repoRoot)
	if err != nil {
		return ProjectInfo{}, err
	}

	baseCfg, configFound := resolveBaseConfig(projRoot, parsed.ConfigPath, tools.vitestVersion)
	return ProjectInfo{
		ConfigMissing:     !configFound,
		RunDir:            resolveRealPath(workDir),
		LinkedDirs:        linked,
		ProjectRoot:       projRoot,
		RepoRoot:          repoRoot,
		VitestBin:         tools.vitestBin,
		VitestVersion:     tools.vitestVersion,
		VitestPkgDir:      tools.vitestPkgDir,
		ViteEntry:         tools.viteEntry,
		VitestConfigEntry: tools.vitestConfigEntry,
		BaseConfigFile:    baseCfg,
	}, nil
}

func resolveVitestTooling(projRoot, repoRoot string) (toolingResolution, error) {
	bin := findVitestBin(projRoot, repoRoot)
	if bin == "" {
		return toolingResolution{}, runner.MarkUsageError(fmt.Errorf("vitest binary not found in %s", projRoot))
	}

	vitestPkgDir := findPackageDir(projRoot, repoRoot, bin, string(pkgVitest))
	version := "unknown"
	var vitestCfgEntry string
	if vitestPkgDir != "" {
		if v := readPackageVersion(filepath.Join(vitestPkgDir, string(manifestPkgJSON))); v != "" {
			version = v
		}
		vitestCfgEntry = firstExistingFile(
			filepath.Join(vitestPkgDir, string(dirDist), "config.js"),
			filepath.Join(vitestPkgDir, string(dirDist), "config.mjs"),
		)
	}

	viteEntry := resolveViteEntry(projRoot, repoRoot, vitestPkgDir)
	return toolingResolution{
		vitestBin:         bin,
		vitestVersion:     version,
		vitestPkgDir:      vitestPkgDir,
		viteEntry:         viteEntry,
		vitestConfigEntry: vitestCfgEntry,
	}, nil
}

func findVitestBin(projRoot, repoRoot string) string {
	for _, dir := range ancestorDirs(projRoot, repoRoot) {
		cand := filepath.Join(dir, string(dirNodeModules), ".bin", string(pkgVitest))
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand
		}
	}
	if p, err := exec.LookPath(string(pkgVitest)); err == nil {
		return p
	}
	return ""
}

func resolveViteEntry(projRoot, repoRoot, vitestPkgDir string) string {
	vitePkgDir := findPackageDir(projRoot, repoRoot, "", string(pkgVite))
	if vitePkgDir == "" && vitestPkgDir != "" {
		// In pnpm's non-hoisted layout, vite lives beside or inside vitest's real package dir.
		for _, cand := range []string{
			filepath.Join(filepath.Dir(vitestPkgDir), string(pkgVite)),
			filepath.Join(vitestPkgDir, string(dirNodeModules), string(pkgVite)),
		} {
			if fileExists(filepath.Join(cand, string(manifestPkgJSON))) {
				vitePkgDir = resolveRealPath(cand)
				break
			}
		}
	}
	if vitePkgDir == "" {
		return ""
	}
	return firstExistingFile(
		filepath.Join(vitePkgDir, string(dirDist), "node", "index.js"),
		filepath.Join(vitePkgDir, string(dirDist), "node", "index.mjs"),
	)
}

func firstExistingFile(candidates ...string) string {
	for _, c := range candidates {
		if fileExists(c) {
			return c
		}
	}
	return ""
}

func findPackageDir(projRoot, repoRoot, binPath, pkgName string) string {
	for _, dir := range ancestorDirs(projRoot, repoRoot) {
		cand := filepath.Join(dir, string(dirNodeModules), pkgName)
		if fileExists(filepath.Join(cand, string(manifestPkgJSON))) {
			return resolveRealPath(cand)
		}
	}
	if binPath != "" && pkgName == string(pkgVitest) {
		if realBin, err := filepath.EvalSymlinks(binPath); err == nil {
			dir := filepath.Dir(realBin)
			for i := 0; i < 3; i++ {
				if fileExists(filepath.Join(dir, string(manifestPkgJSON))) {
					return dir
				}
				parent := filepath.Dir(dir)
				if parent == dir {
					break
				}
				dir = parent
			}
		}
	}
	return ""
}

func ancestorDirs(start, stop string) []string {
	var dirs []string
	cur := start
	for {
		dirs = append(dirs, cur)
		if cur == stop {
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return dirs
}

func readPackageVersion(pkgJSON string) string {
	data, err := os.ReadFile(pkgJSON)
	if err != nil {
		return ""
	}
	var parsed struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		return ""
	}
	return parsed.Version
}

// vitestConfigNames are the config files Vitest looks for, in its order of preference.
func vitestConfigNames() []string {
	var names []string
	for _, stem := range []string{"vitest.config", "vite.config"} {
		for _, ext := range []string{".ts", ".mts", ".cts", ".js", ".mjs", ".cjs"} {
			names = append(names, stem+ext)
		}
	}
	return names
}

// resolveBaseConfig finds the config file Vitest would load for this root: --config resolved
// against the root, or else the first standard name in the root (Vitest 5) or in the root and
// its parents (Vitest 3 and 4). found is false only when --config names no file.
func resolveBaseConfig(projRoot, cliConfig, vitestVersion string) (path string, found bool) {
	if cliConfig != "" {
		p := cliConfig
		if !filepath.IsAbs(p) {
			p = filepath.Join(projRoot, p)
		}
		if !fileExists(p) {
			return "", false
		}
		return resolveRealPath(p), true
	}
	walkUp := majorBit(vitestVersion) != majorV5
	for dir := projRoot; ; dir = filepath.Dir(dir) {
		for _, name := range vitestConfigNames() {
			if p := filepath.Join(dir, name); fileExists(p) {
				return resolveRealPath(p), true
			}
		}
		if !walkUp || filepath.Dir(dir) == dir {
			return "", true
		}
	}
}
