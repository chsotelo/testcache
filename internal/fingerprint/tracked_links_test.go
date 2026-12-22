package fingerprint

import (
	"slices"
	"testing"
)

// The listing tells symlinks apart with and without the tag column -v adds.
func TestParseTrackedLinksWithAndWithoutTags(t *testing.T) {
	const blob = " 1111111111111111111111111111111111111111 0\t"
	plain := "120000" + blob + "b/link\x00100644" + blob + "file\x00120000" + blob + "a\x00"
	tagged := "H 120000" + blob + "b/link\x00H 100644" + blob + "file\x00S 120000" + blob + "a\x00"
	for name, in := range map[string]string{"plain": plain, "tagged": tagged} {
		if got := parseTrackedLinks([]byte(in)); !slices.Equal(got, []string{"a", "b/link"}) {
			t.Errorf("%s: %q", name, got)
		}
	}
}
