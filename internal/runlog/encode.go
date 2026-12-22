package runlog

import (
	"encoding/json"
	"fmt"
	"slices"
)

// trimStage is how far EncodeLine cuts a record that does not fit in one line.
type trimStage struct {
	textBytes, argv, events, attrs int
}

// trimStages get harsher in turn; the last one keeps only bounded fields, so it always fits.
var trimStages = []trimStage{
	{textBytes: maxTextBytes, argv: maxArgvItems, events: maxEvents, attrs: 16},
	{textBytes: maxArgBytes, argv: maxArgvItems, events: maxEvents, attrs: 8},
	{textBytes: maxArgBytes, argv: maxArgvItems, events: 16, attrs: 4},
	{textBytes: maxCodeBytes, argv: 4, events: 0, attrs: 0},
}

// EncodeLine renders rec as one newline-terminated JSON line of at most maxLineBytes, however
// long its arguments, error, events or paths are.
func EncodeLine(rec Record) ([]byte, error) {
	if rec.Anomalies == nil {
		rec.Anomalies = []Anomaly{}
	}
	line, err := json.Marshal(rec)
	for _, stage := range trimStages {
		if err != nil || len(line) < maxLineBytes {
			break
		}
		line, err = json.Marshal(trimRecord(rec, stage))
	}
	if err != nil {
		return nil, fmt.Errorf("encode run record: %w", err)
	}
	return append(line, '\n'), nil
}

// trimRecord returns a copy of rec cut to the bounds of one stage.
func trimRecord(rec Record, s trimStage) Record {
	out := rec
	cut := func(v string) string { return TruncateText(v, s.textBytes) }
	out.Argv = trimArgv(rec.Argv, s)
	out.Error, out.Cwd, out.RepoRoot = cut(rec.Error), cut(rec.Cwd), cut(rec.RepoRoot)
	out.TCVersion = cut(rec.TCVersion)
	out.Env.Node, out.Env.Vitest = cut(rec.Env.Node), cut(rec.Env.Vitest)
	out.Env.PackageManager, out.Env.ConfigFile = cut(rec.Env.PackageManager), cut(rec.Env.ConfigFile)
	out.Anomalies = make([]Anomaly, len(rec.Anomalies))
	for i, a := range rec.Anomalies {
		out.Anomalies[i] = Anomaly{Code: a.Code, Detail: cut(a.Detail)}
	}
	kept := min(len(rec.Events), s.events)
	out.EventsDropped += len(rec.Events) - kept
	out.Events = make([]Event, kept)
	for i, ev := range rec.Events[:kept] {
		ev.Msg = cut(ev.Msg)
		ev.Attrs = trimAttrs(ev.Attrs, s)
		out.Events[i] = ev
	}
	return out
}

func trimAttrs(attrs map[string]string, s trimStage) map[string]string {
	if len(attrs) == 0 || s.attrs == 0 {
		return nil
	}
	keys := sortedKeys(attrs)
	// The error is what a reader needs most.
	if i := slices.Index(keys, AttrError); i > 0 {
		keys = slices.Insert(slices.Delete(keys, i, i+1), 0, AttrError)
	}
	out := make(map[string]string, min(len(keys), s.attrs))
	for _, k := range keys[:min(len(keys), s.attrs)] {
		out[k] = TruncateText(attrs[k], s.textBytes)
	}
	return out
}

func trimArgv(argv []string, s trimStage) []string {
	out := make([]string, 0, min(len(argv), s.argv+1))
	for i, a := range argv {
		if i == s.argv {
			out = append(out, fmt.Sprintf("...(+%d)", len(argv)-s.argv))
			break
		}
		out = append(out, TruncateText(a, min(s.textBytes, maxArgBytes)))
	}
	return out
}
