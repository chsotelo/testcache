package runlog

import (
	"strings"
	"unicode/utf8"
)

// Level says how much an event matters and where it goes (see Logger).
type Level string

// The levels, from least to most severe.
const (
	// LevelDebug is printed with TC_VERBOSE and never stored.
	LevelDebug Level = "debug"
	// LevelInfo is stored and printed with TC_VERBOSE.
	LevelInfo Level = "info"
	// LevelNotice is stored and always printed: something the user should see.
	LevelNotice Level = "notice"
	// LevelWarn is stored and always printed: tc degraded but the run went on.
	LevelWarn Level = "warn"
	// LevelError is stored and always printed: tc itself failed.
	LevelError Level = "error"
)

var levelRank = map[Level]int{LevelDebug: 0, LevelInfo: 1, LevelNotice: 2, LevelWarn: 3, LevelError: 4}

// ParseLevel returns the level named s and whether it is one.
func ParseLevel(s string) (Level, bool) {
	l := Level(s)
	_, ok := levelRank[l]
	return l, ok
}

// AtLeast reports whether l is as severe as other or more.
func (l Level) AtLeast(other Level) bool {
	return levelRank[l] >= levelRank[other]
}

// Component names the part of tc an event comes from.
type Component string

// The components of tc. The js.* ones are the scripts tc loads into Vitest.
const (
	ComponentCLI        Component = "cli"
	ComponentSetup      Component = "setup"
	ComponentDiscover   Component = "discover"
	ComponentHash       Component = "hash"
	ComponentLookup     Component = "lookup"
	ComponentLock       Component = "lock"
	ComponentRun        Component = "run"
	ComponentPersist    Component = "persist"
	ComponentQuarantine Component = "quarantine"
	ComponentGC         Component = "gc"
	ComponentCache      Component = "cache"
	ComponentRunLog     Component = "runlog"
	ComponentJSConfig   Component = "js.config"
	ComponentJSWorker   Component = "js.worker"
	ComponentJSReporter Component = "js.reporter"
)

// EventCode is a stable snake_case name for one kind of event, meant for queries.
type EventCode string

// The event codes tc itself emits. The scripts tc loads into Vitest add their own codes,
// listed in docs/run-log.md.
const (
	EventPhaseTiming         EventCode = "phase_timing"
	EventNormalizeFallback   EventCode = "normalize_fallback"
	EventChangedUnavailable  EventCode = "changed_unavailable"
	EventDiscoveryFailed     EventCode = "discovery_failed"
	EventPassthrough         EventCode = "passthrough"
	EventQueued              EventCode = "queued"
	EventCacheWriteFailed    EventCode = "cache_write_failed"
	EventCacheCorrupt        EventCode = "cache_corrupt"
	EventPersistFailed       EventCode = "persist_failed"
	EventUncacheablePass     EventCode = "uncacheable_pass"
	EventMissingResults      EventCode = "missing_results"
	EventStaticGraphFallback EventCode = "static_graph_fallback"
	EventStaleEntry          EventCode = "stale_entry"
	EventStaleInconclusive   EventCode = "stale_inconclusive"
	EventConfigWarning       EventCode = "config_warning"
	EventQuarantineFailed    EventCode = "quarantine_failed"
	EventLockReleaseFailed   EventCode = "lock_release_failed"
	EventTempCleanupFailed   EventCode = "temp_cleanup_failed"
	EventGCDone              EventCode = "gc_done"
	EventIdleReposRemoved    EventCode = "idle_repos_removed"
	EventIdleRepoFailed      EventCode = "idle_repo_remove_failed"
	EventNodeMismatch        EventCode = "node_version_mismatch"
	EventPanic               EventCode = "panic"
	EventFallback            EventCode = "fallback_plain_vitest"
	EventRunFailed           EventCode = "run_failed"
	EventAlertFailed         EventCode = "alert_failed"
	EventJSEventsUnreadable  EventCode = "js_events_unreadable"
)

// Event is one structured log entry of a run. Repeats of the same level, component, code and
// message are merged: Count says how many there were and Attrs are those of the first.
type Event struct {
	Time      string            `json:"time"`
	Level     Level             `json:"level"`
	Component Component         `json:"component"`
	Code      EventCode         `json:"code"`
	Msg       string            `json:"msg"`
	Attrs     map[string]string `json:"attrs,omitempty"`
	Count     int               `json:"count"`
}

const (
	// maxEvents bounds the distinct events one record keeps; later ones are only counted.
	maxEvents = 64
	// maxTextBytes bounds a message or attribute value.
	maxTextBytes = 2000
	// maxCodeBytes bounds a code or component name.
	maxCodeBytes = 64
)

func (e Event) sameKind(o Event) bool {
	return e.Level == o.Level && e.Component == o.Component && e.Code == o.Code && e.Msg == o.Msg
}

// normalized returns the event with every field inside its bounds: a code or component from
// a script is reduced to [a-z0-9_.], text is cut to maxTextBytes.
func (e Event) normalized() Event {
	e.Code = EventCode(cleanName(string(e.Code), "unknown"))
	e.Component = Component(cleanName(string(e.Component), "unknown"))
	e.Msg = TruncateText(e.Msg, maxTextBytes)
	if len(e.Attrs) > 0 {
		attrs := make(map[string]string, len(e.Attrs))
		for k, v := range e.Attrs {
			attrs[cleanName(k, "attr")] = TruncateText(v, maxTextBytes)
		}
		e.Attrs = attrs
	}
	if e.Count < 1 {
		e.Count = 1
	}
	return e
}

func cleanName(s, fallback string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if b.Len() >= maxCodeBytes {
			break
		}
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_', r == '.':
			b.WriteRune(r)
		case r == '-' || r == ' ':
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return fallback
	}
	return b.String()
}

// TruncateText cuts s to at most limit bytes on a rune boundary, marking the cut with "...".
func TruncateText(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "..."
}
