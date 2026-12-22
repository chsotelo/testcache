package config

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func loadRepoConfig(t *testing.T, content string) (Config, error) {
	t.Helper()
	repo := t.TempDir()
	t.Setenv("TESTCACHE_CONFIG_DIR", t.TempDir())
	if err := os.WriteFile(filepath.Join(repo, "testcache.json"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := Load(repo, repo)
	return cfg, err
}

func TestUnknownKeysWarnWithTheClosestName(t *testing.T) {
	cfg, err := loadRepoConfig(t, `{"$schema":"x","excludes":["a.test.ts"],"MaxWorkers":2}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Warnings) != 1 || !strings.Contains(cfg.Warnings[0], `"excludes"`) || !strings.Contains(cfg.Warnings[0], `did you mean "exclude"`) {
		t.Fatalf("warnings: %q", cfg.Warnings)
	}
}

func TestMalformedExcludeIsAnError(t *testing.T) {
	for _, pattern := range []string{"[a.test.ts", "**/*.{test,spec.ts", "a}.ts"} {
		if _, err := loadRepoConfig(t, `{"exclude":["`+pattern+`"]}`); err == nil || !strings.Contains(err.Error(), "exclude") {
			t.Fatalf("pattern %q accepted: %v", pattern, err)
		}
	}
}

func TestBracesInGlobs(t *testing.T) {
	cases := []struct {
		pattern, path string
		want          bool
	}{
		{"**/*.{test,spec}.ts", "src/a.spec.ts", true},
		{"**/*.{test,spec}.ts", "a.test.ts", true},
		{"**/*.{test,spec}.ts", "a.check.ts", false},
		{"{src,lib/{x,y}}/**", "lib/y/a.ts", true},
		{"{src,lib/{x,y}}/**", "lib/z/a.ts", false},
		{"{id}.test.ts", "{id}.test.ts", true},
	}
	for _, c := range cases {
		if got := MatchGlob(c.pattern, c.path); got != c.want {
			t.Errorf("MatchGlob(%q, %q) = %v, want %v", c.pattern, c.path, got, c.want)
		}
	}
}

func TestByteOrderMarkIsAccepted(t *testing.T) {
	cfg, err := loadRepoConfig(t, "\xef\xbb\xbf{\"maxWorkers\":3}")
	if err != nil || cfg.MaxWorkers != 3 {
		t.Fatalf("cfg=%+v err=%v", cfg, err)
	}
}

func TestHugeLimitsAreClamped(t *testing.T) {
	cfg, err := loadRepoConfig(t, `{"maxAgeDays":213504,"maxCacheBytes":1e30}`)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MaxAgeDays != maxMaxAgeDays || cfg.MaxCacheBytes != math.MaxInt64 {
		t.Fatalf("maxAgeDays=%d maxCacheBytes=%d", cfg.MaxAgeDays, cfg.MaxCacheBytes)
	}
}

func TestCacheDirectoriesAreAbsolute(t *testing.T) {
	t.Setenv("TESTCACHE_DIR", "rel-cache")
	t.Setenv("TESTCACHE_CONFIG_DIR", "rel-config")
	for name, resolve := range map[string]func() (string, error){"cache": CacheBaseDir, "config": UserConfigDir} {
		dir, err := resolve()
		if err != nil || !filepath.IsAbs(dir) {
			t.Fatalf("%s dir %q err=%v", name, dir, err)
		}
	}
}
