package vitest

import (
	"fmt"
	"sort"

	"github.com/chsotelo/testcache/internal/cache"
	"github.com/chsotelo/testcache/internal/fingerprint"
	"github.com/chsotelo/testcache/internal/runlog"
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
		Args:             parsed.CacheableFlags,
		TestFile:         relSlashPath(env.proj.RepoRoot, target.absPath),
		TestFileHash:     target.fileHash,
		Env:              env.envPairs,
	}
	// A named project gets its own key. Omitting the field for a suite without projects keeps
	// every existing cache key byte for byte.
	if target.project.name != "" {
		in.VitestProject = target.project.name + "\x00" + target.project.configHash
		in.ProjectFiles = append(append([]cache.DepHash(nil), in.ProjectFiles...), env.projectInputHashes(target.project)...)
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
	if err := env.adoptConfigInputs(*report.MainInputs); err != nil {
		return fmt.Sprintf("config inputs could not be saved: %v", err)
	}
	env.adoptProjectInputs(*report.MainInputs)
	if err := env.loadBaseInputs(); err != nil {
		return fmt.Sprintf("project files unreadable after the run: %v", err)
	}
	// Re-key before the modules are matched, so a pair picks up its resolved project and a
	// project that cannot be cached is stored with its own reason.
	rekeyTargets(env, req.parsed, req.misses)
	env.rekeyDiscovery(req.parsed)
	return req.window.rejectProjectFiles(env)
}

// projectInputHashes hashes the files the last run saw one Vitest project load. They join
// that project's key on top of the files shared by the whole run.
func (e *runEnv) projectInputHashes(id projectIdentity) []cache.DepHash {
	if len(id.inputFiles) == 0 {
		return nil
	}
	out := make([]cache.DepHash, 0, len(id.inputFiles))
	for _, rel := range id.inputFiles {
		abs := joinRepoPath(e.proj.RepoRoot, rel)
		digest, err := hashProjectFile(e.hasher, abs)
		if err != nil {
			digest = hashMissing
		}
		out = append(out, cache.DepHash{Path: rel, Hash: digest})
	}
	return out
}

// noteProjectRefusals installs the projects the reporter resolved, so a pass of a project
// that cannot be cached is stored with that project's own reason and the rest are keyed
// against the resolved config.
func (e *runEnv) noteProjectRefusals(projects []reportedProject) {
	e.adoptReportedProjects(projects)
}

// adoptProjectInputs stores the main-process files each Vitest project was seen to load, so
// a setup file of one project joins that project's key and not every other project's.
func (e *runEnv) adoptProjectInputs(reported reportMainInputs) {
	if !e.projects.active || len(reported.PerProject) == 0 {
		return
	}
	root := relSlashPath(e.proj.RepoRoot, e.proj.ProjectRoot)
	configFile := relSlashPath(e.proj.RepoRoot, e.proj.BaseConfigFile)
	for name, files := range reported.PerProject {
		id, ok := e.projects.lookup(name)
		if !ok || !id.cacheable() {
			continue
		}
		key := cache.ConfigInputsKey(root, configFile, "", name)
		rec := cache.ConfigInputs{Key: key, Files: normalizeRepoPaths(e.proj.RepoRoot, files)}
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

// rekeyDiscovery files the test list found before the run under the discovery key the next
// run will compute, so learning new main-process inputs does not cost a second `vitest list`.
func (e *runEnv) rekeyDiscovery(parsed ParsedArgs) {
	if e.discovery == nil {
		return
	}
	newKey := computeDiscoveryKey(e, parsed, e.discovery.candidates)
	if newKey == e.discovery.key {
		return
	}
	if rec := e.store.LoadDiscovery(e.discovery.key); rec != nil {
		rec.Key = newKey
		if err := e.store.SaveDiscovery(*rec); err != nil {
			e.log.With(runlog.ComponentDiscover).Warn(runlog.EventCacheWriteFailed,
				"could not save the test file list", runlog.AttrError, err)
		}
	}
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
	return a.EnvDir == b.EnvDir && stringSlicesEqual(a.Files, b.Files) && stringSlicesEqual(a.EnvKeys, b.EnvKeys)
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
		if id.root != "" {
			rec.Root = relSlashPath(e.proj.RepoRoot, id.root)
		}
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
		if rec.Root != "" {
			id.root = joinRepoPath(e.proj.RepoRoot, rec.Root)
		}
		scope.byName[id.name] = id
		scope.order = append(scope.order, id.name)
	}
	e.projects = scope
}

// adoptConfigInputs stores the main-process inputs of the run that just finished when they
// differ from the record the base keys were computed with.
func (e *runEnv) adoptConfigInputs(reported reportMainInputs) error {
	rec := cache.ConfigInputs{
		Key:      e.cfgInputsKey,
		Files:    normalizeRepoPaths(e.proj.RepoRoot, reported.Files),
		EnvKeys:  normalizeEnvKeys(reported.EnvKeys),
		Projects: e.storedProjects(),
	}
	if reported.EnvDir != "" {
		rec.EnvDir = relSlashPath(e.proj.RepoRoot, resolveRealPath(reported.EnvDir))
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
