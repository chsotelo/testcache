package vitest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/chsotelo/testcache/internal/cache"
	"github.com/chsotelo/testcache/internal/runlog"
)

const (
	scopeMarker = "testcache-scope:"
	scopeScript = "discovery-scope.mjs"
	// scopeSubdir holds the scope records next to the other per-file metadata.
	scopeSubdir = "meta"
)

// discoveryScope is where Vitest looks for test files, as its resolved config says. Paths
// are relative to the repository root, so every checkout reads the same record.
type discoveryScope struct {
	Root         string         `json:"root"`
	Projects     []scopeProject `json:"projects"`
	ProjectGlobs []string       `json:"projectGlobs,omitempty"`
	// Confirmed is set once a run reported what the config load read: until then an edit to
	// a file the config imports would not be seen, so the test list is not reused.
	Confirmed bool `json:"confirmed"`
}

type scopeProject struct {
	Name          string   `json:"name"`
	Root          string   `json:"root"`
	Dir           string   `json:"dir,omitempty"`
	Include       []string `json:"include,omitempty"`
	IncludeSource []string `json:"includeSource,omitempty"`
	Typecheck     []string `json:"typecheck,omitempty"`
}

func (p scopeProject) dir() string {
	if p.Dir != "" {
		return p.Dir
	}
	return p.Root
}

func (s *discoveryScope) project(name string) (scopeProject, bool) {
	if s == nil {
		return scopeProject{}, false
	}
	for _, p := range s.Projects {
		if p.Name == name {
			return p, true
		}
	}
	return scopeProject{}, false
}

// covers reports whether every listed project is one the scope describes.
func (s *discoveryScope) covers(items []listedFile) bool {
	for _, it := range items {
		if _, ok := s.project(it.ProjectName); !ok && it.ProjectName != "" {
			return false
		}
	}
	return true
}

// testMatcher says which files the include patterns of a scope select.
type testMatcher struct {
	include, inSource []*regexp.Regexp
	roots             []string
}

func (m testMatcher) classify(abs string) (listed, inSource bool) {
	return matchesAny(m.include, abs), matchesAny(m.inSource, abs)
}

func matchesAny(patterns []*regexp.Regexp, p string) bool {
	for _, re := range patterns {
		if re.MatchString(p) {
			return true
		}
	}
	return false
}

// matcher compiles the scope of this checkout. A project glob adds the manifests and scripts
// under it: a new project brings one of them.
func (s *discoveryScope) matcher(repoRoot string) testMatcher {
	var m testMatcher
	if s == nil {
		return m
	}
	abs := func(rel string) string { return filepath.ToSlash(joinRepoPath(repoRoot, rel)) }
	add := func(list *[]*regexp.Regexp, base string, patterns []string) {
		for _, pattern := range patterns {
			dir, _ := globPrefix(base, strings.TrimPrefix(pattern, "!"))
			m.roots = append(m.roots, filepath.FromSlash(dir))
			*list = append(*list, compileGlob(base, pattern))
		}
	}
	m.roots = append(m.roots, filepath.FromSlash(abs(s.Root)))
	for _, p := range s.Projects {
		base := abs(p.dir())
		m.roots = append(m.roots, filepath.FromSlash(base))
		add(&m.include, base, p.Include)
		add(&m.include, base, p.Typecheck)
		add(&m.inSource, base, p.IncludeSource)
	}
	for _, pattern := range s.ProjectGlobs {
		if strings.HasPrefix(pattern, "!") {
			continue
		}
		dir, _ := globPrefix(abs(s.Root), strings.ReplaceAll(pattern, "<rootDir>", "."))
		m.roots = append(m.roots, filepath.FromSlash(dir))
		m.include = append(m.include, regexp.MustCompile(
			"^"+regexp.QuoteMeta(strings.TrimSuffix(dir, "/"))+`/(.*/)?(package\.json|[^/]+\.[cm]?[jt]sx?|[^/]+\.json)$`))
	}
	return m
}

func (e *runEnv) scopePath(fingerprint string) string {
	return filepath.Join(e.store.RepoDir, scopeSubdir, "scope-"+fingerprint+".json")
}

func (e *runEnv) loadScope(fingerprint string) *discoveryScope {
	data, err := os.ReadFile(e.scopePath(fingerprint))
	if err != nil {
		return nil
	}
	var s discoveryScope
	if err := json.Unmarshal(data, &s); err != nil || len(s.Projects) == 0 {
		return nil
	}
	return &s
}

func (e *runEnv) saveScope(fingerprint string, s *discoveryScope) {
	data, err := json.Marshal(s)
	if err == nil {
		p := e.scopePath(fingerprint)
		if err = os.MkdirAll(filepath.Dir(p), 0o700); err == nil {
			err = cache.WriteFileAtomic(p, data, 0o600)
		}
	}
	if err != nil {
		e.log.With(runlog.ComponentDiscover).Warn(runlog.EventCacheWriteFailed,
			"could not save where vitest looks for tests", runlog.AttrError, err)
	}
}

// queryScope loads the Vitest config the way a run does and asks it where it looks for tests.
func queryScope(ctx context.Context, env *runEnv, parsed ParsedArgs) (*discoveryScope, error) {
	if _, err := materializeAssets(env.store.RuntimeDir()); err != nil {
		return nil, err
	}
	script := filepath.Join(env.store.RuntimeDir(), scopeScript)
	nodeEntry := filepath.Join(env.proj.VitestPkgDir, "dist", "node.js")
	input, err := json.Marshal(map[string]string{
		"nodeEntry": nodeEntry, "root": env.proj.ProjectRoot, "mode": parsed.Mode,
		"config": env.proj.BaseConfigFile,
		"dir":    flagValue(parsed.DiscoveryFlags, "dir"), "configLoader": flagValue(parsed.DiscoveryFlags, "configLoader"),
	})
	if err != nil {
		return nil, err
	}
	cmd := exec.Command("node", script)
	cmd.Dir = env.proj.RunDir
	cmd.Env = append(buildChildEnv(), "TESTCACHE_SCOPE_INPUT="+string(input))
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := runInProcessGroup(ctx, cmd); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("vitest config load stopped: %w", ctx.Err())
		}
		return nil, listError{detail: failureDetail(stderr.String(), stdout.String(), err)}
	}
	return parseScope(env.proj.RepoRoot, stdout.String())
}

// flagValue reads the value of one long option out of the forwarded words.
func flagValue(flags []string, name string) string {
	val := ""
	for i := range flags {
		spelled, v, hasEq := strings.Cut(flags[i], "=")
		if !strings.HasPrefix(spelled, "--") || camelCaseOption(spelled[2:]) != name {
			continue
		}
		if !hasEq && i+1 < len(flags) {
			v = flags[i+1]
		}
		val = v
	}
	return val
}

func parseScope(repoRoot, output string) (*discoveryScope, error) {
	idx := strings.LastIndex(output, scopeMarker)
	if idx < 0 {
		return nil, listError{detail: "vitest did not report where it looks for tests"}
	}
	line, _, _ := strings.Cut(output[idx+len(scopeMarker):], "\n")
	var s discoveryScope
	if err := json.Unmarshal([]byte(line), &s); err != nil {
		return nil, listError{detail: "unreadable test scope: " + err.Error()}
	}
	if len(s.Projects) == 0 {
		return nil, listError{detail: "vitest resolved no project"}
	}
	rel := func(p string) string {
		if p == "" {
			return ""
		}
		return relSlashPath(repoRoot, resolveRealPath(p))
	}
	s.Root = rel(s.Root)
	for i := range s.Projects {
		s.Projects[i].Root = rel(s.Projects[i].Root)
		s.Projects[i].Dir = rel(s.Projects[i].Dir)
	}
	return &s, nil
}
