package vitest

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"

	"github.com/chsotelo/testcache/internal/runlog"
)

// dropUnconfirmed removes the cached passes of the pairs a failed run executed again without
// confirming them: the report is missing or unreadable, leaves them out, or blames no file at
// all. They are not quarantined: nothing shows which of them failed.
func dropUnconfirmed(env *runEnv, states []*targetState, reportPath string) {
	report, err := readReport(reportPath)
	known := err == nil
	blamed := slices.ContainsFunc(report.Modules, func(m reportModule) bool { return !m.Passed })
	reported := reportedPairs(report.Modules)
	for _, st := range states {
		if st.hit == nil || (known && blamed && reported.has(st)) {
			continue
		}
		log := env.log.With(runlog.ComponentPersist)
		// The dependency record too: an older list of it could find another entry.
		for _, err := range []error{env.store.DeleteEntry(st.hit.FullKey), env.store.DeleteDeps(st.hit.BaseKey)} {
			if err != nil {
				log.Warn(runlog.EventCacheWriteFailed, "could not delete a cache entry", "file", st.relPath, runlog.AttrError, err)
			}
		}
	}
}

// readReport reads what tc-reporter.mjs wrote about a run. A report that cannot be read is
// an empty one.
func readReport(path string) (reportPayload, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return reportPayload{}, fmt.Errorf("read vitest report: %w", err)
	}
	var report reportPayload
	if err := json.Unmarshal(data, &report); err != nil {
		return reportPayload{}, fmt.Errorf("parse vitest report: %w", err)
	}
	return report, nil
}

type pairSet map[string]struct{}

func reportedPairs(mods []reportModule) pairSet {
	set := make(pairSet, 2*len(mods))
	for _, mod := range mods {
		abs := resolveRealPath(mod.TestPath)
		set[pairID(mod.ProjectName, abs)] = struct{}{}
		// A file whose project was not known before the run is matched by path alone.
		set[pairID("", abs)] = struct{}{}
	}
	return set
}

func (s pairSet) has(st *targetState) bool {
	_, ok := s[pairID(st.project.name, st.absPath)]
	return ok
}
