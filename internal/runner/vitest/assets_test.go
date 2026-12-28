package vitest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A script left out of the list is missing at run time, in the project that uses tc.
func TestEveryScriptIsEmbedded(t *testing.T) {
	entries, err := os.ReadDir(assetsDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if ext := filepath.Ext(name); ext != ".mjs" && ext != ".cjs" {
			continue // package.json and node_modules of the unit tests
		}
		_, err := runtimeAssets.ReadFile(assetsDir + "/" + name)
		if unitTest := strings.HasSuffix(name, ".test.mjs"); unitTest != (err != nil) {
			t.Errorf("%s: embedded = %v", name, err == nil)
		}
	}
}

func TestMaterializingAgainWritesNothing(t *testing.T) {
	dir := t.TempDir()
	if _, err := materializeAssets(dir); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if err := os.Chtimes(filepath.Join(dir, f.Name()), old, old); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := materializeAssets(dir); err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		info, err := os.Stat(filepath.Join(dir, f.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if !info.ModTime().Equal(old) {
			t.Errorf("%s was written again", f.Name())
		}
	}
}
