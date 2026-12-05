package vitest

import (
	"strings"
	"testing"

	"github.com/chsotelo/testcache/internal/cache"
	"github.com/chsotelo/testcache/internal/config"
)

// tc only limits Vitest's workers when testcache.json asks for it. A limit of its own made a
// run that misses the cache slower than plain Vitest, and overrode the project's config.
func TestVitestCmdWorkerLimit(t *testing.T) {
	root := t.TempDir()
	files := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = root + "/tests/f" + string(rune('a'+i)) + ".test.ts"
		}
		return out
	}
	cases := []struct {
		name   string
		limit  int
		cliSet bool
		toRun  int
		want   string
	}{
		{"no limit configured", 0, false, 10, ""},
		{"configured limit", 3, false, 10, "--maxWorkers=3"},
		{"fewer files than the limit", 3, false, 2, "--maxWorkers=2"},
		{"flag given on the command line wins", 3, true, 10, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env := &runEnv{
				store: cache.NewStore(t.TempDir(), root),
				cfg:   config.Config{MaxWorkers: c.limit},
				proj:  ProjectInfo{ProjectRoot: root, RepoRoot: root, VitestBin: "vitest"},
			}
			cmd := buildVitestCmd(vitestCmdRequest{
				env: env, parsed: ParsedArgs{HasMaxWorkers: c.cliSet}, toRun: files(c.toRun),
			})
			got := ""
			for _, arg := range cmd.Args {
				if strings.HasPrefix(arg, "--maxWorkers") {
					got = arg
				}
			}
			if got != c.want {
				t.Fatalf("worker flag = %q, want %q (args %v)", got, c.want, cmd.Args)
			}
		})
	}
}
