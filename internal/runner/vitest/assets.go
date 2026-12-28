package vitest

import (
	"bytes"
	"embed"
	"fmt"
	"os"
	"path/filepath"

	"github.com/chsotelo/testcache/internal/cache"
)

// runtimeAssets are the scripts a run writes into the cache's runtime directory: what Vitest
// and Node are pointed at, and what those load from beside them. The unit tests of the
// directory (*.test.mjs) are not embedded; TestEveryScriptIsEmbedded keeps the list complete.
//
//go:embed assets/analysis-ast.mjs assets/analysis-glob.mjs assets/analysis-imports.mjs assets/analysis.mjs
//go:embed assets/config-env.mjs assets/config-pools.mjs assets/config-projects.mjs
//go:embed assets/config-track-json.mjs assets/coverage-setup.mjs assets/discovery-scope.mjs
//go:embed assets/hooks-common.cjs assets/hooks-env.cjs assets/hooks-fs.cjs assets/hooks-guard.cjs
//go:embed assets/main-callers.cjs assets/main-hooks.cjs assets/main-plugins.cjs assets/main-records.cjs
//go:embed assets/main-state.cjs assets/main-util.mjs assets/project-attach.mjs assets/report-main-inputs.mjs
//go:embed assets/report-modules.mjs assets/report-projects.mjs assets/report-run.mjs assets/tc-preload.cjs
//go:embed assets/tc-reporter.mjs assets/vitest-main.mjs assets/vitest-worker.cjs assets/worker-coverage.cjs
//go:embed assets/worker-hooks.cjs assets/worker-json.cjs assets/worker-record.cjs assets/worker-state.cjs
//go:embed assets/worker-write.cjs assets/wrapper.config.mjs
var runtimeAssets embed.FS

const assetsDir = "assets"

type runtimeFiles struct {
	wrapperConfig string
	coverageSetup string
	reporter      string
}

// materializeAssets writes runtimeAssets into the runtime directory. A file that already
// holds the same bytes is left alone, so a second run writes nothing.
func materializeAssets(runtimeDir string) (runtimeFiles, error) {
	if err := os.MkdirAll(runtimeDir, 0o700); err != nil {
		return runtimeFiles{}, fmt.Errorf("create runtime dir: %w", err)
	}
	entries, err := runtimeAssets.ReadDir(assetsDir)
	if err != nil {
		return runtimeFiles{}, fmt.Errorf("list embedded scripts: %w", err)
	}
	for _, entry := range entries {
		data, err := runtimeAssets.ReadFile(assetsDir + "/" + entry.Name())
		if err != nil {
			return runtimeFiles{}, fmt.Errorf("read embedded %s: %w", entry.Name(), err)
		}
		if err := materialize(runtimeDir, entry.Name(), data); err != nil {
			return runtimeFiles{}, err
		}
	}
	bundle, err := bundleWorkerHooks()
	if err != nil {
		return runtimeFiles{}, err
	}
	if err := materialize(runtimeDir, workerBundle, bundle); err != nil {
		return runtimeFiles{}, err
	}
	return runtimeFiles{
		wrapperConfig: filepath.Join(runtimeDir, "wrapper.config.mjs"),
		coverageSetup: filepath.Join(runtimeDir, "coverage-setup.mjs"),
		reporter:      filepath.Join(runtimeDir, "tc-reporter.mjs"),
	}, nil
}

func materialize(runtimeDir, name string, data []byte) error {
	dst := filepath.Join(runtimeDir, name)
	if existing, err := os.ReadFile(dst); err == nil && bytes.Equal(existing, data) {
		return nil
	}
	if err := cache.WriteFileAtomic(dst, data, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", dst, err)
	}
	return nil
}
