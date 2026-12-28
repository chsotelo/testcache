package vitest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"sort"
	"strings"
)

// projectIdentity is one Vitest project as the reporter described it after resolving the config.
// A cache entry stands for one (project, test file) pair, so two projects that run the same
// file keep two entries and two results.
type projectIdentity struct {
	name string
	root string
	// envDir is where Vite loads this project's .env files from, "" when it loads none.
	envDir     string
	configFile string
	// configHash covers the resolved config fields that change a result: name, root, dir,
	// environment, setupFiles, include/exclude, define, alias, pool options.
	configHash string
	// inputFiles are the main-process files the last run saw this project load.
	inputFiles []string
	// reason is set when this project cannot be cached. The rest of the run still is.
	reason string
}

func (p projectIdentity) cacheable() bool { return p.reason == "" }

// projectScope is how one run tells its projects apart. Zero value is a suite without
// projects: cache keys, discovery records and meta paths stay exactly what they were.
type projectScope struct {
	active  bool
	byName  map[string]projectIdentity
	unnamed []projectIdentity
	order   []string
}

func (s projectScope) lookup(name string) (projectIdentity, bool) {
	if !s.active {
		return projectIdentity{}, false
	}
	p, ok := s.byName[name]
	return p, ok
}

// pairKey is the identity of one (project, file) pair in meta, quarantine and coverage
// records. Without projects it is the file path, so existing records keep matching.
func pairKey(repoRoot string, id projectIdentity, absPath string) string {
	rel := relSlashPath(repoRoot, absPath)
	if id.name == "" {
		return rel
	}
	return id.name + "\x00" + rel
}

// displayPath is how a pair is shown. Vitest prints the file relative to the project's own
// root, with the project label in front. A suite without projects prints the path as given.
func displayPath(rel, projectName string) string {
	if projectName == "" {
		return rel
	}
	return "[" + projectName + "] " + rel
}

// printedPath is the path Vitest prints for a pair: relative to that project's root when the
// project has one, otherwise relative to the Vitest CLI root.
func printedPath(cliRoot string, id projectIdentity, absPath string) string {
	root := cliRoot
	if id.root != "" {
		root = id.root
	}
	return relSlashPath(root, absPath)
}

type reportedProject struct {
	Name       string          `json:"name"`
	Root       string          `json:"root"`
	EnvDir     string          `json:"envDir"`
	ConfigFile string          `json:"configFile"`
	EnvFiles   []string        `json:"envFiles"`
	Browser    bool            `json:"browser"`
	Reason     string          `json:"reason"`
	Config     json.RawMessage `json:"config"`
}

// adoptReportedProjects turns the reporter's project list into the scope later runs key
// against. It keeps the scope unchanged when the run declared no projects.
func (e *runEnv) adoptReportedProjects(projects []reportedProject) {
	if len(projects) == 0 {
		return
	}
	scope := projectScope{active: true, byName: make(map[string]projectIdentity, len(projects))}
	for _, reported := range projects {
		id := projectIdentity{
			name:       reported.Name,
			root:       resolveRealPath(reported.Root),
			configFile: reported.ConfigFile,
			reason:     reported.Reason,
		}
		if reported.EnvDir != "" {
			id.envDir = resolveRealPath(reported.EnvDir)
		}
		if id.cacheable() {
			id.configHash = hashResolvedConfig(reported.Config)
		}
		if id.name == "" {
			scope.unnamed = append(scope.unnamed, id)
			continue
		}
		if _, dup := scope.byName[id.name]; dup {
			id.reason = reasonUnnamedProject
			id.configHash = ""
		}
		scope.byName[id.name] = id
		scope.order = append(scope.order, id.name)
	}
	// A run filtered with --project resolves only the projects it selected. The others keep
	// the identity an earlier run recorded, or the next unfiltered run would find none of
	// their entries. A project deleted from the config lingers here unused: the discovered
	// pairs, not this list, decide what runs.
	for name, known := range e.projects.byName {
		if _, reported := scope.byName[name]; !reported {
			scope.byName[name] = known
			scope.order = append(scope.order, name)
		}
	}
	sort.Strings(scope.order)
	e.projects = scope
}

// hashResolvedConfig hashes the resolved config bytes the reporter emitted. The same project
// always emits the same bytes, so a change to one project's config changes only its hash.
func hashResolvedConfig(raw json.RawMessage) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// reasonUnnamedProject explains a project whose result cannot be stored under its own name.
const reasonUnnamedProject = "vitest project has no unique name (two unnamed projects cannot be told apart)"

// reasonProjectConfigUnread explains a project whose resolved config the reporter could not
// hand back, so tc cannot say what its result depends on.
const reasonProjectConfigUnread = "vitest project config could not be read"

// vitestProjectFilter matches one project name the way Vitest's wildcard does: case-insensitive,
// "*" matches anything, and a leading "!" negates. The returned matched is against the body.
func vitestProjectFilter(pattern, name string) (matched, negated bool) {
	negated = strings.HasPrefix(pattern, "!")
	body := pattern
	if negated {
		body = pattern[1:]
	}
	parts := strings.Split(body, "*")
	var b strings.Builder
	b.WriteString("(?i)^")
	for i, part := range parts {
		if i > 0 {
			b.WriteString(".*")
		}
		b.WriteString(regexp.QuoteMeta(part))
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return false, negated
	}
	return re.MatchString(name), negated
}

// projectSelected reports whether --project filters select name, the way Vitest 4 and 5 do: a
// name a negation matches is out, and otherwise it is in when no positive filter was given or
// one of them matches. Vitest 3 folds "!" into the pattern as a negative lookahead and keeps a
// name when any filter matches, so a filter that both names and excludes the same project
// selects it there and not here. `--project a` and `--project '!a'` agree on every version.
func projectSelected(filters []string, name string) bool {
	if len(filters) == 0 || name == "" {
		return true
	}
	positives := false
	matchedPositive := false
	for _, pattern := range filters {
		matched, negated := vitestProjectFilter(pattern, name)
		if negated {
			if matched {
				return false
			}
			continue
		}
		positives = true
		if matched {
			matchedPositive = true
		}
	}
	return !positives || matchedPositive
}

// cliProjectFilters reads the --project/-p values, in the order given.
func cliProjectFilters(parsed ParsedArgs) []string {
	var out []string
	flags := parsed.DiscoveryFlags
	for i := 0; i < len(flags); i++ {
		name, val, hasEq := strings.Cut(flags[i], "=")
		if name != "--project" && name != "-p" {
			continue
		}
		if !hasEq && i+1 < len(flags) {
			i++
			val = flags[i]
		}
		if val != "" {
			out = append(out, val)
		}
	}
	return out
}
