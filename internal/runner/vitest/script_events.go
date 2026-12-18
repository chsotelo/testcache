package vitest

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/chsotelo/testcache/internal/runlog"
)

const (
	// scriptEventsFile is where the scripts tc loads into Vitest (wrapper.config.mjs,
	// worker-hooks.cjs) append their events, one JSON object per line.
	scriptEventsFile = "events.jsonl"
	// maxScriptEventsBytes bounds how much of that file is read: a run that loops on a failure
	// must not turn it into an unbounded read.
	maxScriptEventsBytes = 4 << 20
	maxScriptEventLine   = 64 << 10
	scriptComponentRoot  = "js."
)

// scriptEvent is one line a script wrote.
type scriptEvent struct {
	Level     string         `json:"level"`
	Component string         `json:"component"`
	Code      string         `json:"code"`
	Msg       string         `json:"msg"`
	Attrs     map[string]any `json:"attrs"`
}

// ingestScriptEvents passes the events the Vitest scripts wrote to the run's logger. Every
// worker reports the same failure, so repeats are merged first and printed once, with their
// count. A missing file means nothing was reported.
func ingestScriptEvents(log *runlog.Logger, path string) {
	jsLog := log.With(runlog.ComponentJSWorker)
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil {
		jsLog.Warn(runlog.EventJSEventsUnreadable, "could not read the events of the vitest scripts", "path", path, runlog.AttrError, err)
		return
	}
	defer func() { _ = f.Close() }() // opened read-only: closing cannot lose data

	var merged []runlog.Event
	index := map[string]int{}
	malformed := 0
	sc := bufio.NewScanner(io.LimitReader(f, maxScriptEventsBytes))
	sc.Buffer(make([]byte, 0, 4096), maxScriptEventLine)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		ev, ok := parseScriptEvent(line)
		if !ok {
			malformed++
			continue
		}
		key := string(ev.Level) + "\x00" + string(ev.Component) + "\x00" + string(ev.Code) + "\x00" + ev.Msg
		if i, seen := index[key]; seen {
			merged[i].Count++
			continue
		}
		index[key] = len(merged)
		merged = append(merged, ev)
	}
	for _, ev := range merged {
		jsLog.Emit(ev)
	}
	if err := sc.Err(); err != nil {
		jsLog.Warn(runlog.EventJSEventsUnreadable, "stopped reading the events of the vitest scripts", runlog.AttrError, err)
	}
	if malformed > 0 {
		jsLog.Warn(runlog.EventJSEventsUnreadable, "ignored malformed events of the vitest scripts", "lines", malformed)
	}
}

// parseScriptEvent decodes one line. An unknown level counts as a warning, and the
// component always names a script (js.*), so a script cannot pass for tc itself.
func parseScriptEvent(line string) (runlog.Event, bool) {
	var raw scriptEvent
	if err := json.Unmarshal([]byte(line), &raw); err != nil || raw.Code == "" {
		return runlog.Event{}, false
	}
	level, ok := runlog.ParseLevel(raw.Level)
	if !ok {
		level = runlog.LevelWarn
	}
	component := raw.Component
	if !strings.HasPrefix(component, scriptComponentRoot) {
		component = scriptComponentRoot + component
	}
	ev := runlog.Event{
		Level: level, Component: runlog.Component(component), Code: runlog.EventCode(raw.Code), Msg: raw.Msg, Count: 1,
	}
	if len(raw.Attrs) > 0 {
		ev.Attrs = make(map[string]string, len(raw.Attrs))
		for k, v := range raw.Attrs {
			ev.Attrs[k] = scriptAttrText(v)
		}
	}
	return ev, true
}

func scriptAttrText(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	default:
		data, err := json.Marshal(x)
		if err != nil {
			return ""
		}
		return string(data)
	}
}
