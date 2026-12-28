package vitest

import (
	"fmt"
)

// Which (project, file) pairs a run owns, and which of them are cached.

type partitionOptions struct {
	noCache bool
}

func partitionHits(env *runEnv, states []*targetState, opts partitionOptions) (hits, misses []*targetState) {
	for _, st := range states {
		relRepo := pairKey(env.proj.RepoRoot, st.project, st.absPath)
		if _, quarantined := env.quarantine.lookupEntry(relRepo); quarantined {
			st.quarantined = true
			misses = append(misses, st)
			continue
		}
		if st.uncacheable != "" {
			misses = append(misses, st)
			continue
		}
		if !opts.noCache && env.lookupCachedEntry(st) {
			hits = append(hits, st)
			continue
		}
		misses = append(misses, st)
	}
	return hits, misses
}

// selectedTargets drops the pairs --project does not select. Discovery lists every project;
// the filter decides which of them this run owns.
func selectedTargets(disc DiscoveryResult, parsed ParsedArgs) (out struct {
	cacheable, excluded []discoveredTarget
}) {
	filters := cliProjectFilters(parsed)
	keep := func(t discoveredTarget) bool { return projectSelected(filters, t.ProjectName) }
	for _, t := range disc.Cacheable {
		if keep(t) {
			out.cacheable = append(out.cacheable, t)
		}
	}
	for _, t := range disc.ExcludedByTC {
		if keep(t) {
			out.excluded = append(out.excluded, t)
		}
	}
	return out
}

func (r *Runner) buildTargetStates(env *runEnv, parsed ParsedArgs, targets []discoveredTarget) ([]*targetState, error) {
	out := make([]*targetState, 0, len(targets))
	filters := cliProjectFilters(parsed)
	for _, target := range targets {
		fileHash, err := env.hasher.HashDependency(target.File)
		if err != nil {
			return nil, fmt.Errorf("hash test file %s: %w", target.File, err)
		}
		project, uncacheable := resolveTargetProject(env, target.ProjectName, filters)
		if !projectSelected(filters, target.ProjectName) {
			continue
		}
		rel := printedPath(env.proj.ProjectRoot, project, target.File)
		baseKey := computeTargetBaseKey(env, parsed, baseKeyTarget{absPath: target.File, fileHash: fileHash, project: project})
		out = append(out, &targetState{
			absPath:     target.File,
			relPath:     displayPath(rel, project.name),
			fileHash:    fileHash,
			baseKey:     baseKey,
			project:     project,
			uncacheable: uncacheable,
		})
	}
	return out, nil
}

// resolveTargetProject matches a discovered pair to the project the last run resolved.
// Before any run has reported projects, a named pair is cached under a provisional identity:
// the run re-keys it once the resolved config is known.
func resolveTargetProject(env *runEnv, name string, filters []string) (projectIdentity, string) {
	if name == "" && !env.projects.active {
		return projectIdentity{}, ""
	}
	if !projectSelected(filters, name) {
		// The pair is not part of this run. An empty reason keeps it out of the uncacheable
		// list; the caller drops it before lookup, so a filtered run never stores a result
		// for a project it did not select.
		return projectIdentity{name: name}, ""
	}
	if id, ok := env.projects.lookup(name); ok {
		if !id.cacheable() {
			return id, id.reason
		}
		return id, ""
	}
	if name == "" {
		// An unnamed pair of a projects run cannot be told from another unnamed one.
		if env.projects.active {
			return projectIdentity{}, reasonUnnamedProject
		}
		return projectIdentity{}, ""
	}
	// The first run has not resolved projects yet: cache under the name discovery reported
	// and re-key once the reporter hands back the resolved config. A name that still matches
	// nothing after that is a project whose config tc could not read.
	if env.projects.active {
		return projectIdentity{name: name}, reasonProjectConfigUnread
	}
	return projectIdentity{name: name}, ""
}
