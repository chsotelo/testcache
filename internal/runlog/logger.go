package runlog

import (
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"
)

// Logger is the one way tc reports what happens during a run. Every event goes to the run
// log record (from LevelInfo up) and to stderr (from LevelNotice up, everything with
// TC_VERBOSE), in one format. A nil *Logger discards everything.
type Logger struct {
	sink      *logSink
	component Component
	silent    bool
}

// logSink is what the loggers derived from one NewLogger share.
type logSink struct {
	mu      sync.Mutex
	trace   *Trace
	out     io.Writer
	verbose bool
	now     func() time.Time
}

// NewLogger returns a logger that records into trace (may be nil) and prints to out (may be
// nil). verbose prints debug and info events too.
func NewLogger(trace *Trace, out io.Writer, verbose bool) *Logger {
	return &Logger{sink: &logSink{trace: trace, out: out, verbose: verbose, now: time.Now}, component: ComponentCLI}
}

// With returns a logger whose events come from component c.
func (l *Logger) With(c Component) *Logger {
	if l == nil {
		return nil
	}
	cp := *l
	cp.component = c
	return &cp
}

// Silent returns a logger that records events but prints none: for failures something else
// already shows the user.
func (l *Logger) Silent() *Logger {
	if l == nil {
		return nil
	}
	cp := *l
	cp.silent = true
	return &cp
}

// Verbose reports whether TC_VERBOSE output is on.
func (l *Logger) Verbose() bool {
	return l != nil && l.sink.verbose
}

// Debug reports a detail printed only with TC_VERBOSE.
func (l *Logger) Debug(code EventCode, msg string, kv ...any) { l.Log(LevelDebug, code, msg, kv...) }

// Info records a fact about the run, printed only with TC_VERBOSE.
func (l *Logger) Info(code EventCode, msg string, kv ...any) { l.Log(LevelInfo, code, msg, kv...) }

// Notice records and prints something the user should see.
func (l *Logger) Notice(code EventCode, msg string, kv ...any) { l.Log(LevelNotice, code, msg, kv...) }

// Warn records and prints a degradation: tc went on without something.
func (l *Logger) Warn(code EventCode, msg string, kv ...any) { l.Log(LevelWarn, code, msg, kv...) }

// Error records and prints a failure of tc itself.
func (l *Logger) Error(code EventCode, msg string, kv ...any) { l.Log(LevelError, code, msg, kv...) }

// Log emits one event. kv holds key, value pairs; an error value is rendered with its whole
// chain. A missing value or a non-string key is kept under "badkey" rather than lost.
func (l *Logger) Log(level Level, code EventCode, msg string, kv ...any) {
	if l == nil {
		return
	}
	l.Emit(Event{Level: level, Component: l.component, Code: code, Msg: msg, Attrs: pairsToAttrs(kv)})
}

// Emit records and prints an event built elsewhere, such as one a script in Vitest wrote.
// An event without a component takes the logger's.
func (l *Logger) Emit(ev Event) {
	if l == nil {
		return
	}
	s := l.sink
	if ev.Component == "" {
		ev.Component = l.component
	}
	ev.Time = FormatTime(s.now())
	ev = ev.normalized()
	if ev.Level.AtLeast(LevelInfo) {
		s.trace.AddEvent(ev)
	}
	if l.silent || s.out == nil || (!s.verbose && !ev.Level.AtLeast(LevelNotice)) {
		return
	}
	line := renderEvent(ev, s.verbose)
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _ = io.WriteString(s.out, line)
}

// renderEvent formats an event for stderr. Without TC_VERBOSE it reads like the rest of tc's
// messages; with it, the code, component and attributes follow in brackets.
func renderEvent(ev Event, verbose bool) string {
	var b strings.Builder
	b.WriteString("tc: ")
	switch ev.Level {
	case LevelDebug, LevelInfo:
		b.WriteString("[verbose] ")
	case LevelWarn:
		b.WriteString("warning: ")
	case LevelError:
		b.WriteString("error: ")
	}
	b.WriteString(ev.Msg)
	if ev.Count > 1 {
		fmt.Fprintf(&b, " (x%d)", ev.Count)
	}
	if detail := ev.Attrs[AttrError]; detail != "" {
		b.WriteString(": ")
		b.WriteString(detail)
	}
	if verbose && ev.Level != LevelDebug {
		fmt.Fprintf(&b, " [%s %s", ev.Component, ev.Code)
		for _, k := range sortedKeys(ev.Attrs) {
			if k != AttrError {
				fmt.Fprintf(&b, " %s=%q", k, ev.Attrs[k])
			}
		}
		b.WriteString("]")
	}
	b.WriteString("\n")
	return b.String()
}

// AttrError is the attribute that holds an error; stderr shows it after the message.
const AttrError = "error"

const badKey = "badkey"

func pairsToAttrs(kv []any) map[string]string {
	if len(kv) == 0 {
		return nil
	}
	attrs := make(map[string]string, (len(kv)+1)/2)
	for i := 0; i < len(kv); i += 2 {
		key, ok := kv[i].(string)
		if !ok || i+1 == len(kv) {
			attrs[badKey] = formatAttr(kv[i])
			i--
			continue
		}
		attrs[key] = formatAttr(kv[i+1])
	}
	return attrs
}

func formatAttr(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case error:
		return describeError(x)
	case time.Duration:
		return x.String()
	case fmt.Stringer:
		return x.String()
	default:
		return fmt.Sprint(x)
	}
}

// describeError renders err; a joined error lists every part.
func describeError(err error) string {
	var joined interface{ Unwrap() []error }
	if errors.As(err, &joined) {
		parts := make([]string, 0, len(joined.Unwrap()))
		for _, e := range joined.Unwrap() {
			parts = append(parts, e.Error())
		}
		return strings.Join(parts, "; ")
	}
	return err.Error()
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
