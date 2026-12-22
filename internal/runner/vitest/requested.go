package vitest

import (
	"os"
	"path/filepath"

	"github.com/chsotelo/testcache/internal/fingerprint"
)

// envVitestEntry is set by the Node preload to the vitest.mjs that was launched.
const envVitestEntry = "TC_VITEST_ENTRY"

const vitestEntryFile = "vitest.mjs"

// requestedVitest returns the Vitest that was asked for when it is not the one tc would run
// for this project: another version, a global or npx copy, or a project without its own.
// Without the preload it is the one installed above the repository root, which happens in a
// package copied without the .git of its monorepo: nothing up there is tracked.
func requestedVitest(workDir, rootDir string) (entry string, foreign bool) {
	root := resolveProjRootHint(workDir, rootDir)
	repoRoot := fingerprint.FindRepoRoot(root)
	tools, err := resolveVitestTooling(root, repoRoot)
	missing := err != nil || tools.vitestPkgDir == ""
	entry = os.Getenv(envVitestEntry)
	if entry == "" {
		if err != nil {
			entry = vitestAbove(root, workDir)
		}
		return entry, entry != ""
	}
	return entry, missing || resolveRealPath(entry) != resolveRealPath(filepath.Join(tools.vitestPkgDir, vitestEntryFile))
}

// vitestAbove finds the Vitest that Node's own lookup would reach from the given directories.
func vitestAbove(dirs ...string) string {
	for _, start := range dirs {
		for dir := start; ; dir = filepath.Dir(dir) {
			if entry := filepath.Join(dir, string(dirNodeModules), string(pkgVitest), vitestEntryFile); fileExists(entry) {
				return entry
			}
			if dir == filepath.Dir(dir) {
				break
			}
		}
	}
	return ""
}
