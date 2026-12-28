package runlog

import (
	"cmp"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const maxReportRepos = 10

// RepoSummary is one repository, named after its directory: a report carries no full path.
type RepoSummary struct {
	Name      string  `json:"name"`
	Runs      int     `json:"runs"`
	HitRate   float64 `json:"hit_rate"`
	NetSavedS float64 `json:"net_saved_s"`
}

// OtherRepos sums the repositories past the ones listed.
type OtherRepos struct {
	Repos     int     `json:"repos"`
	Runs      int     `json:"runs"`
	HitRate   float64 `json:"hit_rate"`
	NetSavedS float64 `json:"net_saved_s"`
}

type repoTotals struct {
	root        string
	runs        int
	cached, ran int
	netSavedS   float64
}

func (b *summaryBuilder) addRepo(r Record) {
	t := b.repos[r.RepoRoot]
	if t == nil {
		t = &repoTotals{root: r.RepoRoot}
		b.repos[r.RepoRoot] = t
	}
	t.runs++
	t.netSavedS += netSavedS(r)
	if r.Mode == ModeCache {
		t.cached += r.Files.Cached
		t.ran += r.Files.Run
	}
}

// rankRepos lists the repositories with most runs and sums the rest.
func rankRepos(repos map[string]*repoTotals) ([]RepoSummary, *OtherRepos) {
	all := make([]*repoTotals, 0, len(repos))
	for _, t := range repos {
		all = append(all, t)
	}
	slices.SortFunc(all, func(a, b *repoTotals) int {
		return cmp.Or(cmp.Compare(b.runs, a.runs), strings.Compare(a.root, b.root))
	})
	names := repoNames(all)
	listed := min(len(all), maxReportRepos)
	out := make([]RepoSummary, 0, listed)
	for i, t := range all[:listed] {
		out = append(out, RepoSummary{Name: names[i], Runs: t.runs, HitRate: ratio(t.cached, t.cached+t.ran), NetSavedS: t.netSavedS})
	}
	if len(all) == listed {
		return out, nil
	}
	rest := OtherRepos{Repos: len(all) - listed}
	cached, ran := 0, 0
	for _, t := range all[listed:] {
		rest.Runs += t.runs
		rest.NetSavedS += t.netSavedS
		cached, ran = cached+t.cached, ran+t.ran
	}
	rest.HitRate = ratio(cached, cached+ran)
	return out, &rest
}

// repoNames gives each repository its directory name, with the parent's when two share it and
// a number when they share that too.
func repoNames(all []*repoTotals) []string {
	baseCount := map[string]int{}
	for _, t := range all {
		baseCount[filepath.Base(t.root)]++
	}
	seen := map[string]int{}
	names := make([]string, len(all))
	for i, t := range all {
		name := unknownName
		if t.root != "" {
			name = filepath.Base(t.root)
			if baseCount[name] > 1 {
				name = filepath.Base(filepath.Dir(t.root)) + "/" + name
			}
		}
		seen[name]++
		if n := seen[name]; n > 1 {
			name += " #" + strconv.Itoa(n)
		}
		names[i] = name
	}
	return names
}
