package runlog

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
)

const (
	maxExampleBytes  = 160
	uncachedPrefix   = "a passing file was not cached: "
	plainPrefix      = "running plain vitest: "
	noReasonRecorded = "no reason recorded"
)

// UncachedSummary says why passing files were not stored. A file counts once per run.
type UncachedSummary struct {
	Passes  int              `json:"passes"`
	Reasons []UncachedReason `json:"reasons"`
}

// UncachedReason is one group of reasons, with the first one seen as example.
type UncachedReason struct {
	Reason  string `json:"reason"`
	Files   int    `json:"files"`
	Example string `json:"example"`
	Hint    string `json:"hint,omitempty"`
}

// PassthroughSummary covers the runs handed to plain Vitest and the time they took.
type PassthroughSummary struct {
	Runs      int                 `json:"runs"`
	DurationS float64             `json:"duration_s"`
	Reasons   []PassthroughReason `json:"reasons"`
}

// PassthroughReason is why some runs went to plain Vitest.
type PassthroughReason struct {
	Reason    string  `json:"reason"`
	Runs      int     `json:"runs"`
	DurationS float64 `json:"duration_s"`
}

var (
	// absolutePath is a path of two or more segments that starts a word; group 2 is the last
	// segment. "@/alias" paths and URLs do not start a word with "/".
	absolutePath = regexp.MustCompile(`(^|[\s'"(=])/(?:[^/\s;:,()'"]+/)+([^/\s;:,()'"]*)`)
	secretPair   = regexp.MustCompile(`(?i)((?:token|secret|passw(?:or)?d|pwd|credential|auth|cookie|(?:api|private|access)[-_.]?key)[A-Za-z0-9_.-]*=)[^\s&;,)'"]+`)
	bearerToken  = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[^\s;,)'"]+`)
	wholeNumber  = regexp.MustCompile(`\b\d+(?:ms|s)?\b`)
)

var reasonHints = map[string]string{
	"network access": "mock the call or the service; tests that use the network are not cached",
	"the config or globalSetup opened a connection":        "keep connections out of the config and globalSetup",
	"modified during the run or less than N before it":     "re-run once files settle; look for a step that writes them right before the tests",
	"changed during the run":                               "do not edit files while tests run; look for generators or watchers",
	"spawned a process":                                    "mock child_process; tests that spawn processes are not cached",
	"the config or globalSetup spawned a process":          "move process spawning out of the config and globalSetup",
	"vitest config disables isolation":                     "remove isolate: false",
	"isolation is off":                                     "remove isolate: false",
	"coverage is enabled":                                  "run with --coverage=false to cache",
	"the run reported N unhandled errors outside any test": "fix the unhandled errors; nothing from such a run is cached",
}

// sanitizeReason removes what a report must not publish: the repository and other absolute
// paths, and anything that looks like a credential.
func sanitizeReason(reason, repoRoot string) string {
	if repoRoot != "" && repoRoot != "/" {
		reason = strings.ReplaceAll(reason, repoRoot+"/", "")
	}
	reason = absolutePath.ReplaceAllString(reason, "${1}.../${2}")
	reason = urlUserInfo.ReplaceAllString(reason, "${1}"+masked+"@")
	reason = secretPair.ReplaceAllString(reason, "${1}"+masked)
	return bearerToken.ReplaceAllString(reason, "${1} "+masked)
}

// reasonHead is the text before the first ':', which names the kind of reason.
func reasonHead(reason string) string {
	head, _, _ := strings.Cut(reason, ":")
	return strings.TrimSpace(head)
}

// uncachedGroup drops what varies between runs: the error quoted in parentheses, counts and
// time margins.
func uncachedGroup(reason string) string {
	head, _, _ := strings.Cut(reasonHead(reason), " (")
	head = strings.Replace(head, "an unhandled error ", "N unhandled errors ", 1)
	return wholeNumber.ReplaceAllString(head, "N")
}

func (b *summaryBuilder) addUncached(r Record) {
	b.out.Uncached.Passes += r.Files.Uncacheable
	for _, ev := range r.Events {
		if ev.Code != EventUncacheablePass {
			continue
		}
		reason := cmp.Or(ev.Attrs["reason"], strings.TrimPrefix(ev.Msg, uncachedPrefix), noReasonRecorded)
		reason = sanitizeReason(reason, r.RepoRoot)
		key := uncachedGroup(reason)
		group := b.reasons[key]
		if group == nil {
			group = &UncachedReason{Reason: key, Example: TruncateText(reason, maxExampleBytes), Hint: reasonHints[key]}
			b.reasons[key] = group
		}
		group.Files += max(ev.Count, 1)
	}
}

// passthroughReason is why the run went to plain Vitest, and whether it did.
func passthroughReason(r Record) (string, bool) {
	for _, ev := range r.Events {
		switch ev.Code {
		case EventPassthrough:
			return reasonHead(strings.TrimPrefix(ev.Msg, plainPrefix)), true
		case EventDiscoveryFailed:
			return "vitest list failed", true
		}
	}
	return noReasonRecorded, r.Mode == ModePassthrough || r.Mode == ModeFallback
}

func (b *summaryBuilder) addPassthrough(r Record) {
	reason, plain := passthroughReason(r)
	if !plain {
		return
	}
	reason = sanitizeReason(reason, r.RepoRoot)
	seconds := float64(r.DurationMs) / msPerSecond
	b.out.Passthrough.Runs++
	b.out.Passthrough.DurationS += seconds
	group := b.plain[reason]
	if group == nil {
		group = &PassthroughReason{Reason: reason}
		b.plain[reason] = group
	}
	group.Runs++
	group.DurationS += seconds
}

func sortedUncached(groups map[string]*UncachedReason) []UncachedReason {
	out := make([]UncachedReason, 0, len(groups))
	for _, g := range groups {
		out = append(out, *g)
	}
	slices.SortFunc(out, func(a, b UncachedReason) int {
		return cmp.Or(cmp.Compare(b.Files, a.Files), strings.Compare(a.Reason, b.Reason))
	})
	return out
}

func sortedPassthrough(groups map[string]*PassthroughReason) []PassthroughReason {
	out := make([]PassthroughReason, 0, len(groups))
	for _, g := range groups {
		out = append(out, *g)
	}
	slices.SortFunc(out, func(a, b PassthroughReason) int {
		return cmp.Or(cmp.Compare(b.Runs, a.Runs), strings.Compare(a.Reason, b.Reason))
	})
	return out
}
