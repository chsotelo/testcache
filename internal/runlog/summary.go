package runlog

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// SummaryVersion is the version of the Summary layout, the output of `tc report --json`.
const SummaryVersion = 1

const (
	msPerSecond    = 1000.0
	maxSinceDays   = 36500
	sinceDayLayout = "2006-01-02"
	unknownName    = "unknown"
)

// SummaryOptions selects the runs a summary covers. Zero values select everything.
type SummaryOptions struct {
	Since    time.Time
	RepoRoot string
}

// Summary is what the run log says tc saved and why files are not cached.
type Summary struct {
	SchemaVersion int                `json:"schema_version"`
	Period        Period             `json:"period"`
	Runs          int                `json:"runs"`
	Modes         []Count            `json:"modes"`
	Versions      []Count            `json:"tc_versions"`
	Time          TimeSummary        `json:"time"`
	Cache         CacheSummary       `json:"cache"`
	Uncached      UncachedSummary    `json:"uncached"`
	Passthrough   PassthroughSummary `json:"passthrough"`
	// Repos are the repositories with most runs; OtherRepos sums the rest.
	Repos         []RepoSummary  `json:"repos"`
	OtherRepos    *OtherRepos    `json:"other_repos,omitempty"`
	Anomalies     []Count        `json:"anomalies"`
	EventsDropped DroppedSummary `json:"events_dropped"`
}

// Period is the start of the first and of the last run covered, both TimeLayout.
type Period struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// Count is how many runs carry a name.
type Count struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// TimeSummary is in seconds. NetSavedS is negative when tc cost more than it saved. The cost
// of recording coverage while tests run is not measured, so it is in none of them.
type TimeSummary struct {
	GrossSavedS float64 `json:"gross_saved_s"`
	QueueWaitS  float64 `json:"queue_wait_s"`
	TCWorkS     float64 `json:"tc_work_s"`
	NetSavedS   float64 `json:"net_saved_s"`
}

// CacheSummary covers the cache-mode runs that had test files. HitRate is 0 to 1.
type CacheSummary struct {
	Runs            int     `json:"runs"`
	FullyCachedRuns int     `json:"fully_cached_runs"`
	FilesCached     int     `json:"files_cached"`
	FilesRun        int     `json:"files_run"`
	HitRate         float64 `json:"hit_rate"`
}

// DroppedSummary counts events the log did not keep: reason counts are then a lower bound.
type DroppedSummary struct {
	Runs   int `json:"runs"`
	Events int `json:"events"`
}

// ParseSince reads a --since value: days ("7d"), hours ("24h") or a UTC date, relative to now.
func ParseSince(value string, now time.Time) (time.Time, error) {
	if day, err := time.Parse(sinceDayLayout, value); err == nil {
		return day, nil
	}
	for suffix, unit := range map[string]time.Duration{"d": 24 * time.Hour, "h": time.Hour} {
		number, found := strings.CutSuffix(value, suffix)
		if !found {
			continue
		}
		if n, err := strconv.Atoi(number); err == nil && n > 0 && n <= maxSinceDays {
			return now.Add(-time.Duration(n) * unit), nil
		}
	}
	return time.Time{}, fmt.Errorf("--since needs <days>d, <hours>h or YYYY-MM-DD, got %q", value)
}

func (o SummaryOptions) selects(r Record) bool {
	if o.RepoRoot != "" && r.RepoRoot != o.RepoRoot {
		return false
	}
	if o.Since.IsZero() {
		return true
	}
	started, err := time.Parse(time.RFC3339, r.Time)
	return err == nil && !started.Before(o.Since)
}

// summaryBuilder accumulates one Summary run by run.
type summaryBuilder struct {
	out                        Summary
	modes, versions, anomalies map[string]int
	reasons                    map[string]*UncachedReason
	plain                      map[string]*PassthroughReason
	repos                      map[string]*repoTotals
}

// Summarize aggregates the runs opts selects. It reads nothing but its arguments.
func Summarize(runs []LoggedRun, opts SummaryOptions) Summary {
	b := &summaryBuilder{
		out:   Summary{SchemaVersion: SummaryVersion},
		modes: map[string]int{}, versions: map[string]int{}, anomalies: map[string]int{},
		reasons: map[string]*UncachedReason{}, plain: map[string]*PassthroughReason{},
		repos: map[string]*repoTotals{},
	}
	for _, r := range runs {
		if opts.selects(r.Record) {
			b.add(r.Record)
		}
	}
	return b.finish()
}

func (b *summaryBuilder) add(r Record) {
	b.out.Runs++
	b.addPeriod(r.Time)
	b.modes[cmp.Or(string(r.Mode), unknownName)]++
	b.versions[cmp.Or(r.TCVersion, unknownName)]++
	for _, a := range r.Anomalies {
		b.anomalies[string(a.Code)]++
	}
	if r.EventsDropped > 0 {
		b.out.EventsDropped.Runs++
		b.out.EventsDropped.Events += r.EventsDropped
	}
	b.addTime(r)
	b.addCache(r)
	b.addUncached(r)
	b.addPassthrough(r)
	b.addRepo(r)
}

// earlier compares instants: the log holds times with and without milliseconds, which do not
// sort as text.
func earlier(a, b string) bool {
	ta, _ := time.Parse(time.RFC3339, a)
	tb, _ := time.Parse(time.RFC3339, b)
	return ta.Before(tb)
}

func (b *summaryBuilder) addPeriod(at string) {
	p := &b.out.Period
	if at == "" {
		return
	}
	if p.From == "" || earlier(at, p.From) {
		p.From = at
	}
	if p.To == "" || earlier(p.To, at) {
		p.To = at
	}
}

func (b *summaryBuilder) addTime(r Record) {
	t := &b.out.Time
	t.GrossSavedS += r.SavedS
	t.QueueWaitS += float64(r.PhasesMs.LockWait) / msPerSecond
	t.TCWorkS += float64(tcWorkMs(r.PhasesMs)) / msPerSecond
}

func tcWorkMs(p PhaseDurations) int64 {
	return p.Discover + p.Hashing + p.Lookup + p.Persist + p.GC
}

func netSavedS(r Record) float64 {
	return r.SavedS - float64(r.PhasesMs.LockWait+tcWorkMs(r.PhasesMs))/msPerSecond
}

func (b *summaryBuilder) addCache(r Record) {
	if r.Mode != ModeCache || r.Files.Cached+r.Files.Run == 0 {
		return
	}
	c := &b.out.Cache
	c.Runs++
	if r.Files.Run == 0 {
		c.FullyCachedRuns++
	}
	c.FilesCached += r.Files.Cached
	c.FilesRun += r.Files.Run
}

func (b *summaryBuilder) finish() Summary {
	out := b.out
	out.Time.NetSavedS = out.Time.GrossSavedS - out.Time.QueueWaitS - out.Time.TCWorkS
	out.Cache.HitRate = ratio(out.Cache.FilesCached, out.Cache.FilesCached+out.Cache.FilesRun)
	out.Modes = sortedCounts(b.modes)
	out.Versions = sortedCounts(b.versions)
	out.Anomalies = sortedCounts(b.anomalies)
	out.Uncached.Reasons = sortedUncached(b.reasons)
	out.Passthrough.Reasons = sortedPassthrough(b.plain)
	out.Repos, out.OtherRepos = rankRepos(b.repos)
	return out
}

func ratio(part, total int) float64 {
	if total == 0 {
		return 0
	}
	return float64(part) / float64(total)
}

// sortedCounts orders by count, largest first, then by name.
func sortedCounts(counts map[string]int) []Count {
	out := make([]Count, 0, len(counts))
	for name, n := range counts {
		out = append(out, Count{Name: name, Count: n})
	}
	slices.SortFunc(out, func(a, b Count) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), strings.Compare(a.Name, b.Name))
	})
	return out
}
