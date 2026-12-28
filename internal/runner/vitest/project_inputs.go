package vitest

import (
	"sort"
	"strings"

	"github.com/chsotelo/testcache/internal/cache"
)

// keyProjectFiles lists the project-level files behind a pair's key: those shared by the whole
// run and, for a named Vitest project, that project's own.
func (e *runEnv) keyProjectFiles(id projectIdentity) []cache.DepHash {
	if id.name == "" {
		return e.proj.ProjectFiles
	}
	return append(append([]cache.DepHash(nil), e.proj.ProjectFiles...), e.projectInputHashes(id)...)
}

// projectInputHashes hashes what shapes one Vitest project on top of the files shared by the
// whole run: the config files from its root up, the .env files of its root and envDir, and the
// files the last run saw it load. The result is memoized until loadBaseInputs runs again.
func (e *runEnv) projectInputHashes(id projectIdentity) []cache.DepHash {
	memoKey := strings.Join(append([]string{id.name, id.root, id.envDir}, id.inputFiles...), "\x00")
	if known, ok := e.projectMemo[memoKey]; ok {
		return known
	}
	found := make(map[string]struct{})
	collectRootFiles(found, id.root, e.proj.RepoRoot)
	if id.envDir != "" {
		collectEnvFiles(found, id.envDir)
	}
	for _, rel := range id.inputFiles {
		// Kept even when deleted since: a vanished input hashes as "missing" and changes the key.
		found[joinRepoPath(e.proj.RepoRoot, rel)] = struct{}{}
	}
	out := e.hashUnshared(found)
	if e.projectMemo == nil {
		e.projectMemo = make(map[string][]cache.DepHash)
	}
	e.projectMemo[memoKey] = out
	return out
}

// collectRootFiles adds the config files from a Vite root up to the repository root, and the
// root's own .env files. A root outside the repository is read by itself, not its parents.
func collectRootFiles(found map[string]struct{}, root, repoRoot string) {
	if root == "" {
		return
	}
	dirs := []string{root}
	if rel := relSlashPath(repoRoot, root); rel != ".." && !strings.HasPrefix(rel, "../") {
		dirs = ancestorDirs(root, repoRoot)
	}
	for _, dir := range dirs {
		collectDirConfigFiles(found, dir)
	}
	collectEnvFiles(found, root)
}

// hashUnshared hashes the files that are not already among the ones shared by the whole run.
func (e *runEnv) hashUnshared(found map[string]struct{}) []cache.DepHash {
	shared := make(map[string]struct{}, len(e.proj.ProjectFiles))
	for _, pf := range e.proj.ProjectFiles {
		shared[pf.Path] = struct{}{}
	}
	out := make([]cache.DepHash, 0, len(found))
	for abs := range found {
		rel := relSlashPath(e.proj.RepoRoot, abs)
		if _, dup := shared[rel]; dup {
			continue
		}
		digest, err := hashProjectFile(e.hasher, abs)
		if err != nil {
			digest = hashMissing
		}
		out = append(out, cache.DepHash{Path: rel, Hash: digest})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}
