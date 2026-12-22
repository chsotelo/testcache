package vitest

import (
	"bytes"
	"embed"
	"fmt"
	"os"
	"path/filepath"

	"github.com/chsotelo/testcache/internal/cache"
)

// hookAssets are the scripts the materialized runner files load from their own directory.
//
//go:embed assets/hooks-common.cjs assets/hooks-fs.cjs assets/hooks-guard.cjs assets/hooks-env.cjs
//go:embed assets/tc-preload.cjs assets/main-hooks.cjs assets/analysis.mjs
var hookAssets embed.FS

// materializeHookAssets writes hookAssets next to the wrapper config.
func materializeHookAssets(runtimeDir string) error {
	entries, err := hookAssets.ReadDir("assets")
	if err != nil {
		return fmt.Errorf("list embedded hooks: %w", err)
	}
	for _, entry := range entries {
		data, err := hookAssets.ReadFile("assets/" + entry.Name())
		if err != nil {
			return fmt.Errorf("read embedded %s: %w", entry.Name(), err)
		}
		dst := filepath.Join(runtimeDir, entry.Name())
		if existing, err := os.ReadFile(dst); err == nil && bytes.Equal(existing, data) {
			continue
		}
		if err := cache.WriteFileAtomic(dst, data, 0o644); err != nil {
			return fmt.Errorf("write %s: %w", dst, err)
		}
	}
	return nil
}
