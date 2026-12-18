package vitest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// writeBuildInfo writes a build info for three files: a.ts imports b.ts, and g.d.ts affects
// the global scope. layout56 is the flat layout of TypeScript 5.6 and later.
func writeBuildInfo(t *testing.T, dir string, layout56 bool, versions [3]string) string {
	t.Helper()
	program := `"fileNames": ["src/a.ts", "src/b.ts", "src/g.d.ts"],
  "fileInfos": ["` + versions[0] + `", {"version": "` + versions[1] + `", "signature": "x"}, {"version": "` + versions[2] + `", "affectsGlobalScope": true}],
  "fileIdsList": [[2]],
  "referencedMap": [[1, 1]],
  "root": [[1, 2], 3]`
	body := "{" + program + `, "version": "5.9.3"}`
	if !layout56 {
		body = `{"program": {` + program + `}, "version": "5.4.2"}`
	}
	p := filepath.Join(dir, tsBuildInfoName)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReadTsBuildInfoLayouts(t *testing.T) {
	for _, layout56 := range []bool{true, false} {
		dir := t.TempDir()
		writeProgramFiles(t, dir)
		p := writeBuildInfo(t, dir, layout56, [3]string{"v1", "v2", "v3"})
		prog, err := readTsBuildInfo(p)
		if err != nil {
			t.Fatalf("layout56=%v: %v", layout56, err)
		}
		base := resolveRealPath(dir)
		a := filepath.Join(base, "src", "a.ts")
		if idx, ok := prog.index[a]; !ok || idx != 0 || !prog.root[0] || !prog.root[1] || !prog.root[2] || !prog.global[2] {
			t.Fatalf("layout56=%v: wrong program %+v", layout56, prog)
		}
		got := prog.closure(0)
		want := []string{a, filepath.Join(base, "src", "b.ts"), filepath.Join(base, "src", "g.d.ts")}
		if !slices.Equal(got, want) {
			t.Fatalf("closure of a.ts = %v, want %v", got, want)
		}
		if got := prog.closure(1); len(got) != 2 {
			t.Fatalf("b.ts reaches itself and the global file, got %v", got)
		}
	}
}

func TestReadTsBuildInfoRejectsWhatItDoesNotUnderstand(t *testing.T) {
	cases := map[string]string{
		"no files":          `{"version": "5.9.3"}`,
		"infos mismatch":    `{"fileNames": ["a.ts"], "fileInfos": []}`,
		"bad reference":     `{"fileNames": ["a.ts"], "fileInfos": ["v"], "fileIdsList": [[7]], "referencedMap": [[1, 1]]}`,
		"bad root":          `{"fileNames": ["a.ts"], "fileInfos": ["v"], "root": [[1, 9]]}`,
		"no version":        `{"fileNames": ["a.ts"], "fileInfos": [{"signature": "s"}]}`,
		"unknown info type": `{"fileNames": ["a.ts"], "fileInfos": [42]}`,
	}
	for name, body := range cases {
		p := filepath.Join(t.TempDir(), tsBuildInfoName)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := readTsBuildInfo(p); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

// A build info written for other contents of a project file is not used.
// writeProgramFiles writes the three files of writeBuildInfo, each holding its own name.
func writeProgramFiles(t *testing.T, dir string) {
	t.Helper()
	for rel, content := range map[string]string{"src/a.ts": "a", "src/b.ts": "b", "src/g.d.ts": "g"} {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMismatchOnDisk(t *testing.T) {
	dir := t.TempDir()
	writeProgramFiles(t, dir)
	match := writeBuildInfo(t, dir, true, [3]string{sha256Hex("a"), sha256Hex("b"), sha256Hex("g")})
	prog, err := readTsBuildInfo(match)
	if err != nil {
		t.Fatal(err)
	}
	if file, err := prog.mismatchOnDisk(); file != "" || err != nil {
		t.Fatalf("matching contents: got %q, %v", file, err)
	}
	stale := writeBuildInfo(t, dir, true, [3]string{sha256Hex("a"), sha256Hex("old b"), sha256Hex("g")})
	if prog, err = readTsBuildInfo(stale); err != nil {
		t.Fatal(err)
	}
	if file, _ := prog.mismatchOnDisk(); !strings.HasSuffix(file, "b.ts") {
		t.Fatalf("want b.ts reported, got %q", file)
	}
}

// TypeScript 7 records shorter hashes than a sha256: tc cannot check them against the disk.
func TestUnreadableVersions(t *testing.T) {
	dir := t.TempDir()
	writeProgramFiles(t, dir)
	for _, tc := range []struct {
		version string
		want    bool
	}{
		{sha256Hex("a"), false},
		{"c9144830a46cb2f9f489ae37c6045ab8", true},
		{strings.ToUpper(sha256Hex("a")), true},
	} {
		prog, err := readTsBuildInfo(writeBuildInfo(t, dir, true, [3]string{tc.version, sha256Hex("b"), sha256Hex("g")}))
		if err != nil {
			t.Fatal(err)
		}
		if got := prog.unreadableVersions(); got != tc.want {
			t.Errorf("version %q: unreadable=%v, want %v", tc.version, got, tc.want)
		}
	}
}

func TestTsconfigInputsFollowsExtends(t *testing.T) {
	repo := resolveRealPath(t.TempDir())
	write := func(rel, content string) {
		p := filepath.Join(repo, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("tsconfig.base.json", `{ "extends": "@scope/cfg/strict", }`)
	write("node_modules/@scope/cfg/strict.json", `{ /* shared */ "compilerOptions": {} }`)
	write("pkg/tsconfig.json", `{
  // relative, without its extension
  "extends": ["../tsconfig.base", "./local.json"],
  "include": ["src", "http://not/a/comment"],
}`)
	write("pkg/local.json", `{}`)
	root := filepath.Join(repo, "pkg", "app")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := tsconfigInputs(root, "", repo)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		filepath.Join(root, "tsconfig.json"),
		filepath.Join(repo, "pkg", "tsconfig.json"),
		filepath.Join(repo, "tsconfig.base.json"),
		filepath.Join(repo, "pkg", "local.json"),
		filepath.Join(repo, "node_modules", "@scope", "cfg", "strict.json"),
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got  %v\nwant %v", got, want)
	}

	write("pkg/tsconfig.json", `{ "extends": "missing-package" }`)
	if _, err := tsconfigInputs(root, "", repo); err == nil {
		t.Fatal("an extends that resolves nowhere must be an error")
	}
	if _, err := tsconfigInputs(t.TempDir(), "", t.TempDir()); err == nil {
		t.Fatal("no tsconfig.json at all must be an error")
	}
}

func TestStripJSONC(t *testing.T) {
	in := `{
  // line comment with "quotes"
  "a": "keeps // and /* inside strings */",
  /* block */ "b": [1, 2,],
  "c": "escaped \" quote, then a comma",
}`
	var got map[string]any
	if err := json.Unmarshal(stripJSONC([]byte(in)), &got); err != nil {
		t.Fatalf("not JSON after stripping: %v", err)
	}
	want := map[string]any{"a": "keeps // and /* inside strings */", "b": []any{1.0, 2.0}, "c": "escaped \" quote, then a comma"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %v\nwant %v", got, want)
	}
}
