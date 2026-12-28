package vitest

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/chsotelo/testcache/internal/cache"
	"github.com/chsotelo/testcache/internal/fingerprint"
)

type baseKeyTarget struct {
	absPath  string
	fileHash string
	project  projectIdentity
}

func computeTargetBaseKey(env *runEnv, parsed ParsedArgs, target baseKeyTarget) string {
	normVer := ""
	if env.cfg.NormalizeHash {
		normVer = fingerprint.NormalizeVersion
	}
	in := fingerprint.BaseKeyInputs{
		FormatVersion:    cache.FormatVersion,
		NormalizeVersion: normVer,
		Runner:           string(pkgVitest),
		RunnerVersion:    env.proj.VitestVersion,
		NodeVersion:      env.nodeVer,
		ConfigHash:       env.cfgHash,
		ProjectFiles:     env.proj.ProjectFiles,
		Args:             env.keyArgs(parsed),
		TestFile:         relSlashPath(env.proj.RepoRoot, target.absPath),
		TestFileHash:     target.fileHash,
		Env:              env.envPairs,
	}
	// A named project gets its own key. Omitting the field for a suite without projects keeps
	// every existing cache key byte for byte.
	if target.project.name != "" {
		in.VitestProject = target.project.name + "\x00" + target.project.configHash
		in.ProjectFiles = env.keyProjectFiles(target.project)
	}
	return fingerprint.ComputeBaseKey(in)
}

// refreshInputsAfterRun re-reads git and the base-key inputs now that the run is over, adopts
// the main-process inputs the run reported, re-keys the missed files with them and returns a
// reason when nothing from this run may be cached.
func refreshInputsAfterRun(req persistResultsRequest, report reportPayload) string {
	env := req.env
	env.reloadGitState()
	if report.MainInputs == nil {
		return "vitest did not report what its main process read"
	}
	if report.UncacheableReason != "" {
		return report.UncacheableReason
	}
	if reason := env.rejectNodeMismatch(report.NodeVersion); reason != "" {
		return reason
	}
	// Adopt the resolved projects first: they are stored with the config inputs, so the next
	// run can key every (project, file) pair before it starts Vitest.
	env.noteProjectRefusals(report.Projects)
	if gone := deletedEnvFile(report.Projects); gone != "" {
		return "an env file was deleted while the tests ran: " + relSlashPath(env.proj.RepoRoot, gone)
	}
	started := startedProjects(report.Modules)
	complete := startedEvery(req.parsed, report.Projects, started)
	if err := env.adoptConfigInputs(*report.MainInputs, complete); err != nil {
		return fmt.Sprintf("config inputs could not be saved: %v", err)
	}
	env.adoptProjectInputs(*report.MainInputs, started)
	if err := env.loadBaseInputs(); err != nil {
		return fmt.Sprintf("project files unreadable after the run: %v", err)
	}
	// Re-key before the modules are matched, so a pair picks up its resolved project and a
	// project that cannot be cached is stored with its own reason.
	rekeyTargets(env, req.parsed, req.misses)
	env.confirmDiscovery(req.parsed)
	return req.window.rejectProjectFiles(env)
}

func startedProjects(modules []reportModule) map[string]bool {
	out := make(map[string]bool)
	for _, m := range modules {
		out[m.ProjectName] = true
	}
	return out
}

// startedEvery reports whether the run started a test file of every project of the config.
// Only then has every globalSetup run, so that what was not read is no longer an input.
func startedEvery(parsed ParsedArgs, projects []reportedProject, started map[string]bool) bool {
	if len(cliProjectFilters(parsed)) > 0 {
		return false
	}
	return !slices.ContainsFunc(projects, func(p reportedProject) bool { return !started[p.Name] })
}

// union returns the items of both lists, sorted and unique.
func union(a, b []string) []string {
	out := slices.Concat(a, b)
	slices.Sort(out)
	return slices.Compact(out)
}

// deletedEnvFile returns an env file that existed when a project's config was resolved and
// is gone now.
func deletedEnvFile(projects []reportedProject) string {
	for _, p := range projects {
		for _, file := range p.EnvFiles {
			if !fileExists(file) {
				return file
			}
		}
	}
	return ""
}

// noteProjectRefusals installs the projects the reporter resolved, so a pass of a project
// that cannot be cached is stored with that project's own reason and the rest are keyed
// against the resolved config.
func (e *runEnv) noteProjectRefusals(projects []reportedProject) {
	e.adoptReportedProjects(projects)
}

// adoptProjectInputs stores the main-process files each Vitest project was seen to load, so
// a setup file of one project joins that project's key and not every other project's.
func (e *runEnv) adoptProjectInputs(reported reportMainInputs, started map[string]bool) {
	if !e.projects.active || len(reported.PerProject) == 0 {
		return
	}
	for name, files := range reported.PerProject {
		id, ok := e.projects.lookup(name)
		if !ok || !id.cacheable() {
			continue
		}
		key := e.inputsKey(name)
		rec := cache.ConfigInputs{Key: key, Files: normalizeRepoPaths(e.proj.RepoRoot, files)}
		if previous := e.store.LoadConfigInputs(key); previous != nil && !started[name] {
			rec.Files = union(previous.Files, rec.Files)
		}
		if err := e.store.SaveConfigInputs(rec); err != nil {
			continue
		}
		id.inputFiles = rec.Files
		e.projects.byName[name] = id
	}
}

func rekeyTargets(env *runEnv, parsed ParsedArgs, states []*targetState) {
	for _, st := range states {
		if st.project.name != "" {
			if id, ok := env.projects.lookup(st.project.name); ok {
				st.project = id
				if !id.cacheable() {
					st.uncacheable = id.reason
				}
			}
		}
		st.relPath = displayPath(printedPath(env.proj.ProjectRoot, st.project, st.absPath), st.project.name)
		st.baseKey = computeTargetBaseKey(env, parsed, baseKeyTarget{
			absPath: st.absPath, fileHash: st.fileHash, project: st.project,
		})
	}
}

// reloadConfigInputs picks up a config-inputs record written by another tc process since this
// one started and re-keys states with it. It reports nothing: a failed reload just keeps the keys.
func (e *runEnv) reloadConfigInputs(parsed ParsedArgs, states []*targetState) {
	latest := e.store.LoadConfigInputs(e.cfgInputsKey)
	if latest == nil || (e.cfgInputs != nil && sameConfigInputs(*latest, *e.cfgInputs)) {
		return
	}
	previous := e.cfgInputs
	e.cfgInputs = latest
	if err := e.loadBaseInputs(); err != nil {
		e.cfgInputs = previous
		return
	}
	rekeyTargets(e, parsed, states)
}

func sameConfigInputs(a, b cache.ConfigInputs) bool {
	if len(a.Projects) != len(b.Projects) {
		return false
	}
	for i := range a.Projects {
		if a.Projects[i] != b.Projects[i] {
			return false
		}
	}
	if (a.RerunTriggers == nil) != (b.RerunTriggers == nil) || !slices.Equal(a.RerunTriggers, b.RerunTriggers) {
		return false
	}
	return a.Root == b.Root && a.EnvDir == b.EnvDir && slices.Equal(a.Files, b.Files) && slices.Equal(a.EnvKeys, b.EnvKeys)
}

// storedProjects is the project scope in the form the config-inputs record keeps: sorted by
// name, roots relative to the repository so every checkout reads the same record.
func (e *runEnv) storedProjects() []cache.ConfigProject {
	if !e.projects.active {
		return nil
	}
	out := make([]cache.ConfigProject, 0, len(e.projects.order))
	for _, name := range e.projects.order {
		id := e.projects.byName[name]
		rec := cache.ConfigProject{Name: id.name, ConfigFile: id.configFile, ConfigHash: id.configHash, Reason: id.reason}
		rec.Root = e.relDir(id.root)
		rec.EnvDir = e.relDir(id.envDir)
		out = append(out, rec)
	}
	return out
}

// restoreProjects rebuilds the project scope from the config-inputs record of the last run.
// Without a record the scope stays empty and a named pair is keyed provisionally.
func (e *runEnv) restoreProjects() {
	if e.cfgInputs == nil || len(e.cfgInputs.Projects) == 0 {
		return
	}
	scope := projectScope{active: true, byName: make(map[string]projectIdentity, len(e.cfgInputs.Projects))}
	for _, rec := range e.cfgInputs.Projects {
		id := projectIdentity{name: rec.Name, configFile: rec.ConfigFile, configHash: rec.ConfigHash, reason: rec.Reason}
		id.root = e.absDir(rec.Root)
		id.envDir = e.absDir(rec.EnvDir)
		scope.byName[id.name] = id
		scope.order = append(scope.order, id.name)
	}
	e.projects = scope
}

// adoptConfigInputs stores the main-process inputs of the run that just finished when they
// differ from the record the base keys were computed with. An incomplete run only adds to it.
func (e *runEnv) adoptConfigInputs(reported reportMainInputs, complete bool) error {
	rec := cache.ConfigInputs{
		Key:      e.cfgInputsKey,
		Files:    normalizeRepoPaths(e.proj.RepoRoot, reported.Files),
		EnvKeys:  normalizeEnvKeys(reported.EnvKeys),
		Projects: e.storedProjects(),

		RerunTriggers: replaceAll(reported.ForceRerunTriggers, e.proj.RepoRoot+"/", repoMarker),
	}
	if !complete && e.cfgInputs != nil {
		rec.Files = union(e.cfgInputs.Files, rec.Files)
		rec.EnvKeys = union(e.cfgInputs.EnvKeys, rec.EnvKeys)
	}
	if reported.Root != "" {
		rec.Root = e.relDir(resolveRealPath(reported.Root))
	}
	if reported.EnvDir != "" {
		rec.EnvDir = e.relDir(resolveRealPath(reported.EnvDir))
	}
	if e.cfgInputs != nil && sameConfigInputs(rec, *e.cfgInputs) {
		return nil
	}
	if err := e.store.SaveConfigInputs(rec); err != nil {
		return err
	}
	e.cfgInputs = &rec
	return nil
}

// repoMarker stands for the repository root in what every checkout shares.
const repoMarker = "<repo>/"

// rerunTriggers returns the forceRerunTriggers of the last run, nil when they are unknown.
func (e *runEnv) rerunTriggers() []string {
	if e.cfgInputs == nil {
		return nil
	}
	return replaceAll(e.cfgInputs.RerunTriggers, repoMarker, e.proj.RepoRoot+"/")
}

// replaceAll replaces in every item, keeping nil apart from empty.
func replaceAll(items []string, old, next string) []string {
	if items == nil {
		return nil
	}
	out := make([]string, len(items))
	for i, item := range items {
		out[i] = strings.ReplaceAll(item, old, next)
	}
	return out
}

// relDir and absDir convert a directory to and from its record form; "" stays unset.
func (e *runEnv) relDir(abs string) string {
	if abs == "" {
		return ""
	}
	return relSlashPath(e.proj.RepoRoot, abs)
}

func (e *runEnv) absDir(rel string) string {
	if rel == "" {
		return ""
	}
	return joinRepoPath(e.proj.RepoRoot, rel)
}

// normalizeRepoPaths converts absolute paths to sorted, unique repo-relative slash paths.
// Paths outside the repo are kept (as "../..."): a config may import from anywhere.
func normalizeRepoPaths(repoRoot string, absPaths []string) []string {
	seen := make(map[string]struct{}, len(absPaths))
	out := make([]string, 0, len(absPaths))
	for _, p := range absPaths {
		rel := relSlashPath(repoRoot, resolveRealPath(p))
		if _, dup := seen[rel]; dup {
			continue
		}
		seen[rel] = struct{}{}
		out = append(out, rel)
	}
	sort.Strings(out)
	return out
}
