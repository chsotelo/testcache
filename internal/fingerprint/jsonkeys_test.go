package fingerprint

import (
	"os"
	"path/filepath"
	"testing"
)

func hashReads(t *testing.T, content string, reads ...string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "m.json")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := NewHasher(filepath.Dir(p), nil, nil).HashJSONReads(p, reads)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestHashJSONReads(t *testing.T) {
	const base = `{"a.title":"A","b":{"x":1,"list":["p","q"]},"c":null}`
	cases := map[string]struct {
		changed string
		reads   []string
		same    bool
	}{
		"another key changes":            {`{"a.title":"A","b":{"x":2,"list":["p","q"]},"c":null}`, []string{`g["a.title"]`}, true},
		"a key is added":                 {`{"a.title":"A","b":{"x":1,"list":["p","q"]},"c":null,"d":"new"}`, []string{`g["a.title"]`}, true},
		"formatting changes":             {"{\n \"a.title\": \"A\", \"b\": {\"x\":1,\"list\":[\"p\",\"q\"]}, \"c\": null}", []string{`g["a.title"]`, `k[]`}, true},
		"the key read changes":           {`{"a.title":"B","b":{"x":1,"list":["p","q"]},"c":null}`, []string{`g["a.title"]`}, false},
		"the key read is removed":        {`{"b":{"x":1,"list":["p","q"]},"c":null}`, []string{`g["a.title"]`}, false},
		"a key read as absent appears":   {`{"a.title":"A","b":{"x":1,"list":["p","q"]},"c":null,"d":"new"}`, []string{`g["d"]`}, false},
		"a key is added to an enumerate": {`{"a.title":"A","b":{"x":1,"list":["p","q"]},"c":null,"d":"new"}`, []string{`k[]`}, false},
		"a nested value changes":         {`{"a.title":"A","b":{"x":2,"list":["p","q"]},"c":null}`, []string{`g["b"]`, `g["b","x"]`}, false},
		"only the object was reached":    {`{"a.title":"A","b":{"x":2,"list":["p","q"]},"c":null}`, []string{`g["b"]`}, true},
		"an array grows":                 {`{"a.title":"A","b":{"x":1,"list":["p","q","r"]},"c":null}`, []string{`g["b","list","length"]`}, false},
		"null becomes the string null":   {`{"a.title":"A","b":{"x":1,"list":["p","q"]},"c":"null"}`, []string{`g["c"]`}, false},
		"an object becomes a string":     {`{"a.title":"A","b":"object","c":null}`, []string{`g["b"]`}, false},
		"the root becomes an array":      {`["A"]`, nil, false},
		"the file stops being JSON":      {`{"a.title":"A",`, []string{`g["a.title"]`}, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if same := hashReads(t, base, tc.reads...) == hashReads(t, tc.changed, tc.reads...); same != tc.same {
				t.Fatalf("same hash = %v, want %v", same, tc.same)
			}
		})
	}
}

func TestSplitJSONReadsRoundTrip(t *testing.T) {
	reads := []string{`g["a.title"]`, `k[]`}
	path, got, partial := SplitJSONReads(JoinJSONReads("i18n/en.json", reads))
	if path != "i18n/en.json" || !partial || len(got) != 2 || got[0] != reads[0] {
		t.Fatalf("got %q %v %v", path, got, partial)
	}
	if path, _, partial := SplitJSONReads("src/a.ts"); path != "src/a.ts" || partial {
		t.Fatalf("a plain path must come back as it is: %q %v", path, partial)
	}
}
