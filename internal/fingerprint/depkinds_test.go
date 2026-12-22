package fingerprint

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRecordedDepKindsNoticeWhatTheyStandFor(t *testing.T) {
	root := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		abs := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("a.ts", "// one\nexport const a = 1;\n")
	write("dir/sub/x", "x")
	write("v1", "1")
	write("v2", "1")
	write("package.json", `{"version":"1","main":"a.js"}`)
	if err := os.Symlink("v1", filepath.Join(root, "cur")); err != nil {
		t.Fatal(err)
	}
	h := NewHasher(root, nil, nil)
	hash := func(dep string) string {
		t.Helper()
		got, err := h.HashRecordedDep(dep)
		if err != nil {
			t.Fatalf("hash %q: %v", dep, err)
		}
		return got
	}
	deps := []string{
		JoinDep("a.ts", DepPlain), JoinDep("a.ts", DepRaw), JoinDep("a.ts", DepMode),
		JoinDep("dir", DepPlain), JoinDep("dir", DepTree), JoinDep("cur", DepLink), JoinDep("package.json", DepManifest),
	}
	before := map[string]string{}
	for _, dep := range deps {
		before[dep] = hash(dep)
	}
	changed := func(dep string) bool { return hash(dep) != before[dep] }

	write("a.ts", "// two\nexport const a = 1;\n")
	if changed(deps[0]) || !changed(deps[1]) || changed(deps[2]) {
		t.Errorf("a comment edit: plain=%v raw=%v mode=%v", changed(deps[0]), changed(deps[1]), changed(deps[2]))
	}
	write("package.json", `{"version":"2","main":"a.js"}`)
	if changed(deps[6]) {
		t.Error("a field that does not decide resolution changed the manifest hash")
	}
	write("package.json", `{"version":"2","main":"b.js"}`)
	if !changed(deps[6]) {
		t.Error("main changed and the manifest hash did not")
	}
	if err := os.Chmod(filepath.Join(root, "a.ts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !changed(deps[2]) {
		t.Error("an execute bit changed and the mode hash did not")
	}
	write("dir/sub/y", "y")
	if changed(deps[3]) || !changed(deps[4]) {
		t.Errorf("a nested file: listing=%v tree=%v", changed(deps[3]), changed(deps[4]))
	}
	if err := os.Remove(filepath.Join(root, "dir", "sub", "x")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(root, "dir", "sub")); err != nil {
		t.Fatal(err)
	}
	write("dir/sub", "now a file")
	if !changed(deps[3]) {
		t.Error("a directory became a file and its parent's listing did not change")
	}
	if err := os.Remove(filepath.Join(root, "cur")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("v2", filepath.Join(root, "cur")); err != nil {
		t.Fatal(err)
	}
	if !changed(deps[5]) {
		t.Error("a link was retargeted to identical content and its hash did not change")
	}
}

func TestParseTrackedLinks(t *testing.T) {
	out := []byte("100644 aaaa 0\tfile\x00120000 bbbb 0\tz/link\x00120000 cccc 0\ta\x00")
	got := parseTrackedLinks(out)
	if len(got) != 2 || got[0] != "a" || got[1] != "z/link" {
		t.Fatalf("links = %v", got)
	}
}

func TestNodeOptionsKeyIgnoresOnlyTCsPreload(t *testing.T) {
	own := "--require /opt/tc/lib/testcache/node-preload.cjs"
	cases := map[string]struct {
		value string
		set   bool
	}{
		"":  {"", false},
		own: {"", false},
		"--require \"/a b/lib/testcache/node-preload.cjs\"": {"", false},
		own + " --disable-proto=delete":                     {"--disable-proto=delete", true},
		"--require ./other.cjs":                             {"--require ./other.cjs", true},
	}
	for in, want := range cases {
		t.Setenv(NodeOptionsKey, in)
		value, set := LookupEnvValue(NodeOptionsKey)
		if value != want.value || set != want.set {
			t.Errorf("NODE_OPTIONS=%q: got %q %v, want %q %v", in, value, set, want.value, want.set)
		}
		found := false
		for _, pair := range CollectAllowlistedEnv([]string{NodeOptionsKey}) {
			if pair.Key == NodeOptionsKey {
				found = pair.Value == want.value && pair.Set == want.set
			}
		}
		if !found {
			t.Errorf("NODE_OPTIONS=%q is not in the base key as %q", in, want.value)
		}
	}
}
