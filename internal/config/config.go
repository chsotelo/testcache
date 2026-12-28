package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type configFileName string

const (
	// DefaultMaxConcurrentRuns limits concurrent Vitest processes per repo.
	DefaultMaxConcurrentRuns = 1
	// DefaultMaxCacheBytes caps repo cache size at 1 GiB by default.
	DefaultMaxCacheBytes int64 = 1 << 30
	// DefaultMaxAgeDays expires unused cache entries after 30 days by default.
	DefaultMaxAgeDays = 30
	// maxMaxAgeDays is the largest age honoured: far beyond any use, far below what a
	// time.Duration holds.
	maxMaxAgeDays = 100_000
	// DefaultNormalizeHash enables comment-insensitive source hashing by default.
	DefaultNormalizeHash = true
	// DefaultRevalidateRate sets the probability of re-running a cache hit to detect flakiness.
	DefaultRevalidateRate                = 0.02
	defaultConfigFile     configFileName = "testcache.json"
	userConfigFile        configFileName = "config.json"
	// EnvDisable is the environment variable that turns every tc integration into a no-op.
	EnvDisable = "TC_DISABLE"
	// EnvVerbose prints every event of a run, with its code and attributes.
	EnvVerbose = "TC_VERBOSE"
)

// Config holds user and repository configuration for testcache.
type Config struct {
	Exclude           []string `json:"exclude"`
	Env               []string `json:"env"`
	MaxConcurrentRuns int      `json:"maxConcurrentRuns"`
	// MaxConcurrentRunsSet tells a number a config file chose from the default.
	MaxConcurrentRunsSet bool `json:"-"`
	// MaxWorkers caps the Vitest workers of a run. Zero leaves the number to Vitest and to the
	// project's own config, so a run that misses the cache uses what plain Vitest would.
	MaxWorkers    int   `json:"maxWorkers"`
	MaxCacheBytes int64 `json:"maxCacheBytes"`
	MaxAgeDays    int   `json:"maxAgeDays"`
	// UserMaxAgeDays is maxAgeDays as the user config (or the default) has it. It alone decides
	// when the caches of other repositories are deleted.
	UserMaxAgeDays int     `json:"-"`
	NormalizeHash  bool    `json:"normalizeHash"`
	RevalidateRate float64 `json:"revalidateRate"`
	// AlertCommand runs through /bin/sh -c with the run-log line on stdin when a run has
	// anomalies. Only the user config sets it.
	AlertCommand string `json:"alertCommand"`
	// TrackJSON lists JSON files a test depends on key by key instead of as a whole, as written
	// in the config files. TrackJSONFiles is what those patterns match on disk, absolute.
	TrackJSON      []string `json:"trackJson"`
	TrackJSONFiles []string `json:"-"`
	// Warnings lists what the config files say that tc ignores, for the caller to show.
	Warnings []string `json:"-"`
	// PartialReports keeps caching runs whose report a machine reads, which then lists only
	// the files that ran.
	PartialReports bool `json:"partialReports"`
}

type rawConfig struct {
	TrackJSON         []string `json:"trackJson"`
	Exclude           []string `json:"exclude"`
	Env               []string `json:"env"`
	MaxConcurrentRuns int      `json:"maxConcurrentRuns"`
	MaxWorkers        int      `json:"maxWorkers"`
	MaxCacheBytes     clamped  `json:"maxCacheBytes"`
	MaxAgeDays        clamped  `json:"maxAgeDays"`
	NormalizeHash     *bool    `json:"normalizeHash"`
	RevalidateRate    *float64 `json:"revalidateRate"`
	AlertCommand      *string  `json:"alertCommand"`
	warnings          []string
	PartialReports    *bool `json:"partialReports"`
}

// IsDisabled reports whether TC_DISABLE asks tc to step aside (any value except empty and "0").
func IsDisabled() bool {
	v := os.Getenv(EnvDisable)
	return v != "" && v != "0"
}

// IsVerbose reports whether TC_VERBOSE asks for every event of a run on stderr.
func IsVerbose() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(EnvVerbose))) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}

// Load reads and merges config files from user config dir, repo root, and project root.
// It also returns a deterministic hash of the effective configuration.
func Load(repoRoot, projectRoot string) (Config, string, error) {
	cfg := Config{
		MaxConcurrentRuns: DefaultMaxConcurrentRuns,
		MaxCacheBytes:     DefaultMaxCacheBytes,
		MaxAgeDays:        DefaultMaxAgeDays,
		UserMaxAgeDays:    DefaultMaxAgeDays,
		NormalizeHash:     DefaultNormalizeHash,
		RevalidateRate:    DefaultRevalidateRate,
	}

	var paths []string
	if userDir, err := UserConfigDir(); err == nil && userDir != "" {
		paths = append(paths, filepath.Join(userDir, string(userConfigFile)))
		paths = append(paths, filepath.Join(userDir, string(defaultConfigFile)))
	}
	userFiles := len(paths)
	if repoRoot != "" {
		paths = append(paths, filepath.Join(repoRoot, string(defaultConfigFile)))
	}
	if projectRoot != "" && projectRoot != repoRoot {
		paths = append(paths, filepath.Join(projectRoot, string(defaultConfigFile)))
	}

	root := repoRoot
	if root == "" {
		root = projectRoot
	}
	for i, p := range paths {
		fromUser := i < userFiles
		loaded, err := readConfigFile(p)
		if err != nil {
			return Config{}, "", err
		}
		if loaded != nil {
			if !fromUser {
				dropUserOnlySettings(p, loaded)
			}
			cfg = mergeConfigs(cfg, *loaded)
			if fromUser {
				cfg.UserMaxAgeDays = cfg.MaxAgeDays
			}
			cfg.Warnings = append(cfg.Warnings, loaded.warnings...)
			if err := validateGlobs(loaded.Exclude); err != nil {
				return Config{}, "", fmt.Errorf("parse config %s: exclude %w", p, err)
			}
			var files, ignored []string
			if fromUser {
				files, err = expandTrackJSON(filepath.Dir(p), loaded.TrackJSON)
			} else {
				files, ignored, err = repoTrackJSON(p, root, loaded.TrackJSON)
			}
			if err != nil {
				return Config{}, "", fmt.Errorf("parse config %s: %w", p, err)
			}
			cfg.Warnings = append(cfg.Warnings, ignored...)
			cfg.TrackJSONFiles = append(cfg.TrackJSONFiles, files...)
		}
	}

	cfg.Exclude = dedupSorted(cfg.Exclude)
	cfg.Env = dedupSorted(cfg.Env)
	cfg.TrackJSON = dedupSorted(cfg.TrackJSON)
	cfg.TrackJSONFiles = dedupSorted(cfg.TrackJSONFiles)
	return cfg, hashConfig(cfg), nil
}

// UserConfigDir returns ~/.config/testcache unless TESTCACHE_CONFIG_DIR is set.
func UserConfigDir() (string, error) {
	if v := os.Getenv("TESTCACHE_CONFIG_DIR"); v != "" {
		return absDir("TESTCACHE_CONFIG_DIR", v)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".config", "testcache"), nil
}

// CacheBaseDir returns ~/.cache/testcache unless TESTCACHE_DIR is set.
func CacheBaseDir() (string, error) {
	if v := os.Getenv("TESTCACHE_DIR"); v != "" {
		return absDir("TESTCACHE_DIR", v)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".cache", "testcache"), nil
}

// absDir makes a directory taken from the environment absolute. tc never changes its working
// directory, but the Vitest it starts runs in the project root: a relative value would name
// one directory here and another there.
func absDir(name, value string) (string, error) {
	abs, err := filepath.Abs(value)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", name, err)
	}
	return abs, nil
}

// utf8BOM is the byte order mark some editors, mostly on Windows, start a file with.
var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

func readConfigFile(path string) (*rawConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read config %s: %w", path, err)
	}
	data = bytes.TrimPrefix(data, utf8BOM)
	var c rawConfig
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", path, err)
	}
	c.warnings = unknownKeyWarnings(path, data)
	return &c, nil
}

func mergeConfigs(base Config, over rawConfig) Config {
	out := base
	out.Exclude = append(append([]string(nil), base.Exclude...), over.Exclude...)
	out.Env = append(append([]string(nil), base.Env...), over.Env...)
	out.TrackJSON = append(append([]string(nil), base.TrackJSON...), over.TrackJSON...)
	if over.MaxConcurrentRuns > 0 {
		out.MaxConcurrentRuns = over.MaxConcurrentRuns
		out.MaxConcurrentRunsSet = true
	}
	if over.MaxWorkers > 0 {
		out.MaxWorkers = over.MaxWorkers
	}
	if over.MaxCacheBytes > 0 {
		out.MaxCacheBytes = int64(over.MaxCacheBytes)
	}
	if over.MaxAgeDays > 0 {
		// Bounded so the age in nanoseconds does not overflow into minutes.
		out.MaxAgeDays = int(min(over.MaxAgeDays, maxMaxAgeDays))
	}
	if over.NormalizeHash != nil {
		out.NormalizeHash = *over.NormalizeHash
	}
	if over.RevalidateRate != nil {
		out.RevalidateRate = clampRate(*over.RevalidateRate)
	}
	if over.PartialReports != nil {
		out.PartialReports = *over.PartialReports
	}
	if over.AlertCommand != nil {
		out.AlertCommand = *over.AlertCommand
	}
	return out
}

// expandTrackJSON resolves patterns such as "src/locales/*.json" against the directory of the
// config file that lists them. A "*" does not cross a directory.
func expandTrackJSON(dir string, patterns []string) ([]string, error) {
	var out []string
	for _, pattern := range patterns {
		matches, err := globFiles(dir, pattern)
		if err != nil {
			return nil, fmt.Errorf("trackJson %q: %w", pattern, err)
		}
		for _, m := range matches {
			if real, err := filepath.EvalSymlinks(m); err == nil {
				out = append(out, real)
			}
		}
	}
	return out, nil
}

// globFiles is filepath.Glob for a pattern that may hold {a,b} alternatives.
func globFiles(dir, pattern string) ([]string, error) {
	alternatives, err := expandBraces(pattern)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, alt := range alternatives {
		matches, err := filepath.Glob(filepath.Join(dir, filepath.FromSlash(alt)))
		if err != nil {
			return nil, err
		}
		out = append(out, matches...)
	}
	return out, nil
}

func clampRate(rate float64) float64 {
	if rate < 0 {
		return 0
	}
	if rate > 1 {
		return 1
	}
	return rate
}

func dedupSorted(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		if item == "" {
			continue
		}
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	sort.Strings(out)
	return out
}

func hashConfig(cfg Config) string {
	// Only what can change a test result is hashed into baseKey. GC bounds cannot, and neither
	// can maxWorkers or maxConcurrentRuns: tc only caches isolated test files, whose result does
	// not depend on how many run at once (the --maxWorkers flag is left out of the key for the
	// same reason).
	keyCfg := struct {
		Exclude       []string `json:"exclude"`
		Env           []string `json:"env"`
		NormalizeHash bool     `json:"normalizeHash"`
		// Left out when unset, so a repository that does not use it keeps its keys.
		TrackJSON []string `json:"trackJson,omitempty"`
	}{
		Exclude:       cfg.Exclude,
		Env:           cfg.Env,
		NormalizeHash: cfg.NormalizeHash,
		TrackJSON:     cfg.TrackJSON,
	}
	b, _ := json.Marshal(keyCfg)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
