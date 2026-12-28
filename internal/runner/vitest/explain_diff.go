package vitest

import (
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/chsotelo/testcache/internal/cache"
	"github.com/chsotelo/testcache/internal/fingerprint"
)

// Saying which input of a cache key changed since the last pass.

func diffBaseInputs(env *runEnv, parsed ParsedArgs, st *targetState, meta *cache.TestFileMeta) []string {
	var reasons []string
	if env.nodeUncached && meta.NodeVersion != "" {
		reasons = append(reasons, fmt.Sprintf("node version changed or uncached (was %s)", meta.NodeVersion))
	} else if meta.NodeVersion != env.nodeVer {
		reasons = append(reasons, fmt.Sprintf("node version changed (%s→%s)", meta.NodeVersion, env.nodeVer))
	}
	if meta.RunnerVersion != env.proj.VitestVersion {
		reasons = append(reasons, fmt.Sprintf("vitest version changed (%s→%s)", meta.RunnerVersion, env.proj.VitestVersion))
	}
	if meta.ConfigHash != env.cfgHash {
		reasons = append(reasons, "testcache.json config changed")
	}
	reasons = append(reasons, diffDepSlice(env, "config/lockfile", meta.ProjectFiles, env.keyProjectFiles(st.project))...)
	if args := env.keyArgs(parsed); !slices.Equal(meta.Args, args) {
		reasons = append(reasons, fmt.Sprintf("vitest flags changed (%v→%v)", meta.Args, args))
	}
	if meta.TestFileHash != st.fileHash {
		reasons = append(reasons, fmt.Sprintf("test file changed: %s (%s→%s)", st.relPath, shortHash(meta.TestFileHash), shortHash(st.fileHash)))
	}
	reasons = append(reasons, diffEnvSnapshots(meta.AllowEnv, toEnvSnapshots(env.store, env.envPairs))...)
	return reasons
}

// diffDerivedDeps names the files that have appeared since the last pass where they take part
// in resolving its imports.
func diffDerivedDeps(env *runEnv, old []cache.DepHash) []string {
	known := make(map[string]struct{}, len(old))
	paths := make([]string, len(old))
	for i, d := range old {
		known[d.Path], paths[i] = struct{}{}, d.Path
	}
	var reasons []string
	for _, dep := range env.derivedDeps(paths) {
		if _, ok := known[dep]; !ok {
			reasons = append(reasons, "new file that imports may resolve to or through: "+displayDepPath(env, dep))
		}
	}
	return reasons
}

func diffDepsAndEnv(env *runEnv, meta *cache.TestFileMeta) []string {
	reasons := diffDerivedDeps(env, meta.LastPassDeps)
	for _, oldDep := range meta.LastPassDeps {
		if _, kind := fingerprint.SplitDep(oldDep.Path); kind == fingerprint.DepLoadSet {
			reasons = append(reasons, diffLoadSet(env, oldDep)...)
			continue
		}
		curHash, err := env.hashDep(oldDep.Path)
		shown := displayDepPath(env, oldDep.Path)
		if err != nil {
			reasons = append(reasons, fmt.Sprintf("dependency unreadable: %s", shown))
			continue
		}
		if curHash == oldDep.Hash {
			continue
		}
		switch {
		case oldDep.Hash == hashMissing && curHash != hashMissing:
			reasons = append(reasons, fmt.Sprintf("new file: %s (%s→%s)", shown, hashMissing, shortHash(curHash)))
		case oldDep.Hash != hashMissing && curHash == hashMissing:
			reasons = append(reasons, fmt.Sprintf("missing file: %s (%s→%s)", shown, shortHash(oldDep.Hash), hashMissing))
		default:
			reasons = append(reasons, fmt.Sprintf("dependency changed: %s (%s→%s)", shown, shortHash(oldDep.Hash), shortHash(curHash)))
		}
	}
	for _, oldEnv := range meta.LastPassDynamicEnv {
		val, set := fingerprint.LookupEnvValue(oldEnv.Key)
		cur := toEnvSnapshots(env.store, []fingerprint.EnvPair{{Key: oldEnv.Key, Value: val, Set: set}})[0]
		if oldEnv.Set != cur.Set || (cur.Set && oldEnv.Value != cur.Value) {
			reasons = append(reasons, formatEnvChange(oldEnv.Key, formatEnvVal(oldEnv.Value, oldEnv.Set), formatEnvVal(cur.Value, cur.Set)))
		}
	}
	reasons = append(reasons, diffGlobDeps(env, meta.LastPassGlobs)...)
	return reasons
}

func diffGlobDeps(env *runEnv, globs []cache.GlobHash) []string {
	var reasons []string
	for _, g := range globs {
		curHash, err := fingerprint.HashGlob(env.proj.RepoRoot, g.GlobDep, env.hasher)
		shownBase := displayDepPath(env, g.BaseDir)
		if err != nil {
			reasons = append(reasons, fmt.Sprintf("glob unreadable: %s (base: %s)", g.Glob, shownBase))
			continue
		}
		if curHash != g.Hash {
			reasons = append(reasons, fmt.Sprintf("glob changed: %s (base: %s) (%s→%s)", g.Glob, shownBase, shortHash(g.Hash), shortHash(curHash)))
		}
	}
	return reasons
}

func diffDepSlice(env *runEnv, label string, oldList, curList []cache.DepHash) []string {
	oldMap := make(map[string]string, len(oldList))
	for _, d := range oldList {
		oldMap[d.Path] = d.Hash
	}
	curMap := make(map[string]string, len(curList))
	for _, d := range curList {
		curMap[d.Path] = d.Hash
	}
	var reasons []string
	for p, curH := range curMap {
		shown := displayDepPath(env, p)
		oldH, ok := oldMap[p]
		if !ok {
			reasons = append(reasons, fmt.Sprintf("new %s: %s (%s)", label, shown, shortHash(curH)))
		} else if oldH != curH {
			reasons = append(reasons, fmt.Sprintf("%s changed: %s (%s→%s)", label, shown, shortHash(oldH), shortHash(curH)))
		}
	}
	for p, oldH := range oldMap {
		if _, ok := curMap[p]; !ok {
			reasons = append(reasons, fmt.Sprintf("missing %s: %s (was %s)", label, displayDepPath(env, p), shortHash(oldH)))
		}
	}
	sort.Strings(reasons)
	return reasons
}

func displayDepPath(env *runEnv, dep string) string {
	if rel, kind := fingerprint.SplitDep(dep); kind == fingerprint.DepLoadSet {
		return shownLoadSet
	} else if kind != fingerprint.DepPlain {
		return displayDepPath(env, rel)
	}
	repoRelPath, reads, partial := fingerprint.SplitJSONReads(dep)
	if partial {
		return fmt.Sprintf("%s (the %d reads this test makes of it)", displayDepPath(env, repoRelPath), len(reads))
	}
	if env.proj.ProjectRoot != "" && env.proj.ProjectRoot != env.proj.RepoRoot {
		abs := filepath.Join(env.proj.RepoRoot, filepath.FromSlash(repoRelPath))
		projRel := relSlashPath(env.proj.ProjectRoot, abs)
		if !strings.HasPrefix(projRel, "..") {
			return projRel
		}
	}
	return repoRelPath
}

func diffEnvSnapshots(oldList, curList []cache.EnvSnapshot) []string {
	oldMap := make(map[string]cache.EnvSnapshot, len(oldList))
	for _, e := range oldList {
		oldMap[e.Key] = e
	}
	curMap := make(map[string]cache.EnvSnapshot, len(curList))
	for _, e := range curList {
		curMap[e.Key] = e
	}
	var reasons []string
	for k, curE := range curMap {
		oldE, ok := oldMap[k]
		if !ok {
			if curE.Set {
				reasons = append(reasons, formatEnvChange(k, unsetEnvDisplay, formatEnvVal(curE.Value, true)))
			}
			continue
		}
		if oldE.Set != curE.Set || (curE.Set && oldE.Value != curE.Value) {
			reasons = append(reasons, formatEnvChange(k, formatEnvVal(oldE.Value, oldE.Set), formatEnvVal(curE.Value, curE.Set)))
		}
	}
	for k, oldE := range oldMap {
		if _, ok := curMap[k]; !ok && oldE.Set {
			reasons = append(reasons, formatEnvChange(k, formatEnvVal(oldE.Value, true), unsetEnvDisplay))
		}
	}
	sort.Strings(reasons)
	return reasons
}

func formatEnvChange(key, oldDisplay, curDisplay string) string {
	if prefix, ok := strings.CutPrefix(key, fingerprint.EnvNamesPrefixKey); ok {
		return "the set of " + prefix + "* environment variables changed (a package the test loads lists them): " +
			fingerprint.DescribeEnvNamesChange(strings.Trim(oldDisplay, `"`), strings.Trim(curDisplay, `"`))
	}
	if key == fingerprint.EnvNamesKey {
		return "the set of environment variables changed (the test lists process.env): " +
			fingerprint.DescribeEnvNamesChange(strings.Trim(oldDisplay, `"`), strings.Trim(curDisplay, `"`))
	}
	// Only hashes of values are kept, so a change between two set values has nothing to show.
	if oldDisplay != unsetEnvDisplay && curDisplay != unsetEnvDisplay && hasSecretValue(key) {
		return fmt.Sprintf("env var changed: %s (its value)", key)
	}
	if hasSecretValue(key) {
		oldDisplay, curDisplay = presence(oldDisplay), presence(curDisplay)
	}
	return fmt.Sprintf("env var changed: %s (%s→%s)", key, oldDisplay, curDisplay)
}

func presence(display string) string {
	if display == unsetEnvDisplay {
		return display
	}
	return "<set>"
}

func shortHash(h string) string {
	if h == "" || h == hashMissing {
		return h
	}
	if tag, hexPart, ok := strings.Cut(h, ":"); ok && len(hexPart) > 8 {
		return tag + ":" + hexPart[:8]
	}
	if len(h) > 12 {
		return h[:12]
	}
	return h
}

func formatEnvVal(val string, set bool) string {
	if !set {
		return unsetEnvDisplay
	}
	return fmt.Sprintf("%q", val)
}

func dedupStrings(items []string) []string {
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, it := range items {
		if _, ok := seen[it]; ok {
			continue
		}
		seen[it] = struct{}{}
		out = append(out, it)
	}
	return out
}
