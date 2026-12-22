package vitest

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/chsotelo/testcache/internal/cache"
	"github.com/chsotelo/testcache/internal/config"
	"github.com/chsotelo/testcache/internal/fingerprint"
	"github.com/chsotelo/testcache/internal/runlog"
)

type quarantineMsg string

const (
	quarantineReasonText quarantineMsg = "was cached as passing but failed on re-run with identical inputs; quarantined (likely flaky or depends on an untracked input)"
)

type quarantineIndex struct {
	mu sync.RWMutex
	// byPair is keyed like pairKey; an entry without a project is under the file alone.
	byPair map[string]cache.QuarantineEntry
	// unknown is set when the list could not be read: every file is then held back.
	unknown bool
}

// quarantineUnknownReason explains a file held back because the list could not be read.
const quarantineUnknownReason = "the quarantine list could not be read, so no file is taken from the cache"

func loadQuarantineIndex(store *cache.Store) *quarantineIndex {
	idx := &quarantineIndex{byPair: make(map[string]cache.QuarantineEntry)}
	entries, err := store.LoadQuarantine()
	if err != nil {
		idx.unknown = true
		store.Log.With(runlog.ComponentQuarantine).Warn(runlog.EventQuarantineFailed,
			quarantineUnknownReason, runlog.AttrError, err)
		return idx
	}
	for _, e := range entries {
		idx.byPair[quarantineKey(e)] = e
	}
	return idx
}

// quarantineKey is the pairKey of an entry.
func quarantineKey(e cache.QuarantineEntry) string {
	if e.Project == "" {
		return e.TestFile
	}
	return e.Project + "\x00" + e.TestFile
}

// lookupEntry reports whether the pair must run without the cache.
func (idx *quarantineIndex) lookupEntry(pair string) (cache.QuarantineEntry, bool) {
	if e, ok := idx.listed(pair); ok {
		return e, true
	}
	if idx != nil && idx.unknown {
		return cache.QuarantineEntry{Reason: quarantineUnknownReason}, true
	}
	return cache.QuarantineEntry{}, false
}

// listed reports whether the pair is on the list: under its own project, or under its file
// alone, which covers every project.
func (idx *quarantineIndex) listed(pair string) (cache.QuarantineEntry, bool) {
	if idx == nil {
		return cache.QuarantineEntry{}, false
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if e, ok := idx.byPair[pair]; ok {
		return e, true
	}
	if _, file, named := strings.Cut(pair, "\x00"); named {
		e, ok := idx.byPair[file]
		return e, ok
	}
	return cache.QuarantineEntry{}, false
}

func (idx *quarantineIndex) recordEntry(entry cache.QuarantineEntry) {
	if idx == nil {
		return
	}
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if idx.byPair == nil {
		idx.byPair = make(map[string]cache.QuarantineEntry)
	}
	idx.byPair[quarantineKey(entry)] = entry
}

func shouldRevalidate(rate float64, randFn func() float64) bool {
	if rate <= 0 {
		return false
	}
	if rate >= 1 {
		return true
	}
	if randFn != nil {
		return randFn() < rate
	}
	v, err := cryptoRandFloat64()
	if err != nil {
		return false
	}
	return v < rate
}

func cryptoRandFloat64() (float64, error) {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return 0, err
	}
	// Use top 53 bits to produce a uniform float64 in [0.0, 1.0).
	n := binary.BigEndian.Uint64(buf[:]) >> 11
	return float64(n) / float64(uint64(1)<<53), nil
}

type quarantineRequest struct {
	env         *runEnv
	st          *targetState
	failedTests []string
}

func quarantineStaleTest(req quarantineRequest) error {
	if req.st.fullKey != "" {
		if err := req.env.store.DeleteEntry(req.st.fullKey); err != nil {
			// The quarantine below keeps the stale pass from being replayed anyway.
			req.env.log.With(runlog.ComponentQuarantine).Warn(runlog.EventCacheWriteFailed,
				"could not delete a stale cache entry", "file", req.st.relPath, runlog.AttrError, err)
		}
	}
	failed := append([]string(nil), req.failedTests...)
	if len(failed) == 0 && req.st.relPath != "" {
		failed = []string{req.st.relPath}
	}
	relRepo := relSlashPath(req.env.proj.RepoRoot, req.st.absPath)
	entry := cache.QuarantineEntry{
		TestFile:    relRepo,
		Project:     req.st.project.name,
		Date:        time.Now().UTC().Format(time.RFC3339),
		FailedTests: failed,
		Reason:      string(quarantineReasonText),
	}
	if err := req.env.store.AddQuarantine(entry); err != nil {
		return err
	}
	req.env.quarantine.recordEntry(entry)
	req.env.trace.AddAnomaly(runlog.AnomalyStaleEntry, relRepo+" was cached as passing and failed with identical inputs")
	req.env.log.With(runlog.ComponentQuarantine).Notice(runlog.EventStaleEntry,
		req.st.relPath+" "+string(quarantineReasonText), "file", relRepo)
	return nil
}

// logQuarantineFailure reports a stale pass that could not be quarantined.
func (e *runEnv) logQuarantineFailure(st *targetState, err error) {
	e.log.With(runlog.ComponentQuarantine).Warn(runlog.EventQuarantineFailed,
		"failed to record quarantine for "+st.relPath, "file", st.relPath, runlog.AttrError, err)
}

func formatQuarantineExplainReason(entry cache.QuarantineEntry) string {
	if entry.Reason == quarantineUnknownReason {
		return entry.Reason
	}
	base := "quarantined: " + string(quarantineReasonText)
	if len(entry.FailedTests) > 0 {
		return fmt.Sprintf("%s (failing tests: %s)", base, strings.Join(entry.FailedTests, ", "))
	}
	return base
}

// ListQuarantine returns all quarantined test files for the repository containing workDir.
func (r *Runner) ListQuarantine(workDir string) ([]cache.QuarantineEntry, error) {
	resolved := resolveRealPath(workDir)
	repoRoot := fingerprint.FindRepoRoot(resolved)
	baseDir, err := config.CacheBaseDir()
	if err != nil {
		return nil, err
	}
	store := cache.NewStore(baseDir, repoRoot)
	entries, err := store.LoadQuarantine()
	if err != nil {
		return nil, err
	}
	for i := range entries {
		entries[i].TestFile = displayPath(displayQuarantinePath(repoRoot, resolved, entries[i].TestFile), entries[i].Project)
	}
	return entries, nil
}

// ClearQuarantine removes target from quarantine for the repository containing workDir.
// target is a file, released in every project, or "[project] file" as the list shows it.
func (r *Runner) ClearQuarantine(workDir, target string) (string, bool, error) {
	resolved := resolveRealPath(workDir)
	repoRoot := fingerprint.FindRepoRoot(resolved)
	baseDir, err := config.CacheBaseDir()
	if err != nil {
		return "", false, err
	}
	store := cache.NewStore(baseDir, repoRoot)

	for _, cand := range quarantineTargetCandidates(repoRoot, resolved, target) {
		removed, err := store.RemoveQuarantine(cand)
		if err != nil {
			return "", false, err
		}
		if removed {
			return displayQuarantinePath(repoRoot, resolved, cand), true, nil
		}
	}
	if project, file, ok := splitProjectLabel(target); ok {
		for _, cand := range quarantineTargetCandidates(repoRoot, resolved, file) {
			removed, err := store.RemoveQuarantinePair(project, cand)
			if err != nil {
				return "", false, err
			}
			if removed {
				return displayPath(displayQuarantinePath(repoRoot, resolved, cand), project), true, nil
			}
		}
	}
	return filepath.ToSlash(filepath.Clean(target)), false, nil
}

// splitProjectLabel reads "[project] file", the form displayPath prints.
func splitProjectLabel(target string) (project, file string, ok bool) {
	rest, ok := strings.CutPrefix(target, "[")
	if !ok {
		return "", "", false
	}
	project, file, ok = strings.Cut(rest, "] ")
	return project, file, ok && project != "" && file != ""
}

func displayQuarantinePath(repoRoot, workDir, relRepo string) string {
	abs := filepath.Join(repoRoot, filepath.FromSlash(relRepo))
	rel := relSlashPath(workDir, abs)
	if !strings.HasPrefix(rel, "..") && rel != "." {
		return rel
	}
	return relRepo
}

func quarantineTargetCandidates(repoRoot, workDir, target string) []string {
	absTarget := target
	if !filepath.IsAbs(absTarget) {
		absTarget = filepath.Join(workDir, target)
	}
	cands := []string{
		relSlashPath(repoRoot, resolveRealPath(absTarget)),
		relSlashPath(repoRoot, filepath.Clean(absTarget)),
		filepath.ToSlash(filepath.Clean(target)),
	}
	seen := make(map[string]struct{}, len(cands))
	out := make([]string, 0, len(cands))
	for _, c := range cands {
		if c == "" {
			continue
		}
		if _, ok := seen[c]; !ok {
			seen[c] = struct{}{}
			out = append(out, c)
		}
	}
	return out
}
