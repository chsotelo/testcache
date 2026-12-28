package fingerprint

import (
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// envLoadCorpus adds directories to the corpus, node_modules included.
const envLoadCorpus = "TC_LOADSHAPE_CORPUS"

// TestLoadShapeOracle compares the ranges blankBodies empties with the function bodies a
// real parser finds.
func TestLoadShapeOracle(t *testing.T) {
	root := oracleRepoRoot(t)
	parser := filepath.Join(root, "testdata", "fixture-vitest", "node_modules", "typescript", "lib", "typescript.js")
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node binary not found")
	}
	if _, err := os.Stat(parser); err != nil {
		t.Skip("typescript is not installed in the fixture")
	}
	corpora := []string{filepath.Join(root, "testdata", "oracle-corpus")}
	corpora = append(corpora, filepath.SplitList(os.Getenv(envLoadCorpus))...)

	input := filepath.Join(t.TempDir(), "files.ndjson")
	out, err := os.Create(input)
	if err != nil {
		t.Fatal(err)
	}
	enc := json.NewEncoder(out)
	read, unread := 0, 0
	for _, dir := range corpora {
		err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !IsNormalizableExt(p) || strings.HasSuffix(p, ".css") || !d.Type().IsRegular() {
				return err
			}
			src, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			res := NormalizeSource(p, src)
			if !res.OK {
				unread++
				return nil
			}
			read++
			ext := sourceExt(strings.ToLower(filepath.Ext(p)))
			ranges := bodyRanges(res.Data, ext)
			if !bracketsBalance(p, blankBodies(res.Data, ext)) {
				t.Errorf("%s: the shape does not lex", p)
			}
			return enc.Encode(map[string]any{"path": p, "data": slices.Clone(res.Data), "ranges": ranges})
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := exec.Command(nodeBin, filepath.Join("testdata", "loadshape-oracle.cjs"), parser, input).CombinedOutput()
	t.Logf("lexed=%d not_lexed=%d %s", read, unread, got)
	if err != nil {
		t.Fatalf("oracle failed: %v", err)
	}
}

func bracketsBalance(path string, src []byte) bool {
	l := lexJS(src, isJSXCapableExt(sourceExt(strings.ToLower(filepath.Ext(path)))), false)
	return l.errReason == "" && len(l.stack) == 0
}
