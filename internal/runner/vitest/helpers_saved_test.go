package vitest

import (
	"os"
	"path/filepath"
	"testing"
)

func readProjectFile(t *testing.T, projDir, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(projDir, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func removeProjectFile(t *testing.T, projDir, rel string) {
	t.Helper()
	if err := os.Remove(filepath.Join(projDir, rel)); err != nil {
		t.Fatal(err)
	}
}
