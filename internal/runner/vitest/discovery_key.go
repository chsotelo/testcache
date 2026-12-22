package vitest

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strings"

	"github.com/chsotelo/testcache/internal/cache"
)

// scopeFingerprint covers everything but the files themselves that decides which tests
// Vitest lists: the config and what it read, the flags, the environment and the versions.
func scopeFingerprint(env *runEnv, parsed ParsedArgs) string {
	h := sha256.New()
	writeHashField(h, "fmt", cache.FormatVersion)
	writeHashField(h, "vitestVer", env.proj.VitestVersion)
	writeHashField(h, "nodeVer", env.nodeVer)
	for _, launch := range env.launchInputs() {
		writeHashField(h, "launch", launch)
	}
	for _, pf := range env.proj.ProjectFiles {
		writeHashField(h, "projFile", pf.Path+"\x00"+pf.Hash)
	}
	names := make([]string, 0, len(env.projects.byName))
	for name := range env.projects.byName {
		names = append(names, name)
	}
	sort.Strings(names)
	// A project's own config and setup files are inputs of its include patterns too.
	for _, name := range names {
		for _, pf := range env.projectInputHashes(env.projects.byName[name]) {
			writeHashField(h, "projectFile", name+"\x00"+pf.Path+"\x00"+pf.Hash)
		}
	}
	for _, f := range scopeFlags(parsed.DiscoveryFlags) {
		writeHashField(h, "flag", f)
	}
	for _, ep := range env.envPairs {
		if ep.Set {
			writeHashField(h, "env1", ep.Key+"="+ep.Value)
		} else {
			writeHashField(h, "env0", ep.Key)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// scopeFlags drops --project, which selects among the projects without changing where any
// of them looks.
func scopeFlags(flags []string) []string {
	var out []string
	for i := 0; i < len(flags); i++ {
		name, _, hasEq := strings.Cut(flags[i], "=")
		if name == "--project" || name == "-p" {
			if !hasEq {
				i++
			}
			continue
		}
		out = append(out, flags[i])
	}
	return out
}

// discoveryKey names one test list: the fingerprint, the flags and the files on disk that
// the list can depend on.
func discoveryKey(fingerprint string, parsed ParsedArgs, walked walkResult) string {
	h := sha256.New()
	writeHashField(h, "scope", fingerprint)
	for _, f := range parsed.DiscoveryFlags {
		writeHashField(h, "flag", f)
	}
	for _, entry := range walked.entries {
		writeHashField(h, "file", entry)
	}
	return hex.EncodeToString(h.Sum(nil))
}
