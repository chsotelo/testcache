package integrate

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

const packageManifest = "package.json"

// runsPackageScript reports whether `pnpm vitest` or `yarn vitest` in dir would run a
// package.json script named "vitest" instead of the binary: both look for a script of the
// nearest package first, and tc would drop that script's flags. A manifest that cannot be
// read counts as having the script, so the command is left alone.
func runsPackageScript(dir string) bool {
	for {
		data, err := os.ReadFile(filepath.Join(dir, packageManifest))
		switch {
		case err == nil:
			return declaresVitestScript(data)
		case !errors.Is(err, fs.ErrNotExist):
			return true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

func declaresVitestScript(manifest []byte) bool {
	var parsed struct {
		Scripts map[string]json.RawMessage `json:"scripts"`
	}
	if err := json.Unmarshal(manifest, &parsed); err != nil {
		return true
	}
	_, declared := parsed.Scripts[string(wordVitest)]
	return declared
}
