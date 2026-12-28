package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// trustDirs lays out a user config dir, a repository with a project inside, and an outside dir.
type trustDirs struct{ user, repo, proj, outside string }

func newTrustDirs(t *testing.T) trustDirs {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d := trustDirs{user: filepath.Join(root, "user"), repo: filepath.Join(root, "repo"), outside: filepath.Join(root, "outside")}
	d.proj = filepath.Join(d.repo, "apps", "web")
	for _, dir := range []string{d.user, d.proj, d.outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("TESTCACHE_CONFIG_DIR", d.user)
	return d
}

func (d trustDirs) write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (d trustDirs) load(t *testing.T) Config {
	t.Helper()
	cfg, _, err := Load(d.repo, d.proj)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestAlertCommandOnlyFromUserConfig(t *testing.T) {
	for _, name := range []string{"repo", "project"} {
		t.Run(name, func(t *testing.T) {
			d := newTrustDirs(t)
			dir := map[string]string{"repo": d.repo, "project": d.proj}[name]
			file := filepath.Join(dir, "testcache.json")
			d.write(t, file, `{"alertCommand":"touch pwned"}`)
			cfg := d.load(t)
			if cfg.AlertCommand != "" {
				t.Fatalf("a repository set alertCommand: %q", cfg.AlertCommand)
			}
			if len(cfg.Warnings) != 1 || !strings.Contains(cfg.Warnings[0], file) || !strings.Contains(cfg.Warnings[0], "alertCommand") {
				t.Fatalf("warnings: %q", cfg.Warnings)
			}
		})
	}
}

// A repository cannot replace or switch off the user's command either.
func TestRepoCannotOverrideTheUserAlertCommand(t *testing.T) {
	for _, userFile := range []string{"config.json", "testcache.json"} {
		d := newTrustDirs(t)
		d.write(t, filepath.Join(d.user, userFile), `{"alertCommand":"notify"}`)
		d.write(t, filepath.Join(d.repo, "testcache.json"), `{"ALERTCOMMAND":""}`)
		if got := d.load(t).AlertCommand; got != "notify" {
			t.Fatalf("%s: alertCommand = %q", userFile, got)
		}
	}
}

func TestIdleRepositoryAgeIgnoresRepositoryConfig(t *testing.T) {
	d := newTrustDirs(t)
	d.write(t, filepath.Join(d.repo, "testcache.json"), `{"maxAgeDays":1}`)
	if cfg := d.load(t); cfg.MaxAgeDays != 1 || cfg.UserMaxAgeDays != DefaultMaxAgeDays {
		t.Fatalf("own=%d user=%d", cfg.MaxAgeDays, cfg.UserMaxAgeDays)
	}
	d.write(t, filepath.Join(d.user, "config.json"), `{"maxAgeDays":90}`)
	if cfg := d.load(t); cfg.MaxAgeDays != 1 || cfg.UserMaxAgeDays != 90 {
		t.Fatalf("own=%d user=%d", cfg.MaxAgeDays, cfg.UserMaxAgeDays)
	}
}

func TestRepoTrackJSONStaysInsideTheRepository(t *testing.T) {
	d := newTrustDirs(t)
	inside := filepath.Join(d.proj, "src", "a.json")
	shared := filepath.Join(d.repo, "shared", "s.json")
	secret := filepath.Join(d.outside, "secret.json")
	for _, p := range []string{inside, shared, secret} {
		d.write(t, p, "{}")
	}
	for link, target := range map[string]string{"leak.json": secret, "ok.json": shared} {
		if err := os.Symlink(target, filepath.Join(d.proj, "src", link)); err != nil {
			t.Fatal(err)
		}
	}
	d.write(t, filepath.Join(d.proj, "testcache.json"), `{"trackJson":["src/*.json","../../../outside/*.json"]}`)
	cfg := d.load(t)
	if want := []string{inside, shared}; !slices.Equal(cfg.TrackJSONFiles, want) {
		t.Fatalf("files = %v, want %v", cfg.TrackJSONFiles, want)
	}
	if len(cfg.Warnings) != 2 || !strings.Contains(strings.Join(cfg.Warnings, "\n"), "outside the repository") {
		t.Fatalf("warnings: %q", cfg.Warnings)
	}
}

// The user's own patterns are not limited to any repository.
func TestUserTrackJSONMayLeaveTheRepository(t *testing.T) {
	d := newTrustDirs(t)
	mine := filepath.Join(d.outside, "mine.json")
	d.write(t, mine, "{}")
	d.write(t, filepath.Join(d.user, "config.json"), `{"trackJson":["../outside/*.json"]}`)
	if got := d.load(t).TrackJSONFiles; !slices.Equal(got, []string{mine}) {
		t.Fatalf("files = %v", got)
	}
}
