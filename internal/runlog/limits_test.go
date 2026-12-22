package runlog

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestEncodeLineFitsWhateverTheRecordHolds(t *testing.T) {
	long := strings.Repeat("\x01é", 4000)
	rec := Record{RunID: "r", RepoID: "repo", Cwd: long, RepoRoot: long, Error: long, Argv: []string{long, long}}
	for i := range maxEvents {
		attrs := map[string]string{}
		for j := range 40 {
			attrs[fmt.Sprintf("a%d", j)] = long
		}
		attrs[AttrError] = "kept"
		rec.Events = append(rec.Events, Event{Code: EventCode(fmt.Sprint(i)), Msg: long, Attrs: attrs, Count: 1})
	}
	rec.Anomalies = []Anomaly{{Code: AnomalyInternalError, Detail: long}}

	line, err := EncodeLine(rec)
	if err != nil || len(line) > maxLineBytes {
		t.Fatalf("%d bytes, err=%v", len(line), err)
	}
	var back Record
	if err := json.Unmarshal(line, &back); err != nil {
		t.Fatal(err)
	}
	if back.RunID != "r" || back.RepoID != "repo" || len(back.Events)+back.EventsDropped != maxEvents {
		t.Fatalf("identity and event count must survive: %d events, %d dropped", len(back.Events), back.EventsDropped)
	}
	if len(back.Events) > 0 && len(back.Events[0].Attrs) > 0 && back.Events[0].Attrs[AttrError] != "kept" {
		t.Fatal("the error attribute is kept first")
	}
}

func TestMaskArgv(t *testing.T) {
	cases := map[string]string{
		"tc vitest run tests/a.test.ts": "tc vitest run tests/a.test.ts",
		"-t adds --reporter=verbose":    "-t adds --reporter=verbose",
		"NPM_TOKEN=abc":                 "NPM_TOKEN=***",
		"--token=abc":                   "--token=***",
		"--password abc --run":          "--password *** --run",
		"--env.API_URL=abc":             "--env.API_URL=***",
		"--define=KEY=abc":              "--define=KEY=***",
		"https://u:p@host/x":            "https://***@host/x",
		"--auth --silent":               "--auth --silent",
	}
	for in, want := range cases {
		if got := strings.Join(MaskArgv(strings.Fields(in)), " "); got != want {
			t.Errorf("MaskArgv(%q) = %q, want %q", in, got, want)
		}
	}
}

// Right after a rotation the live file is nearly empty: the baseline comes from the older one.
func TestRepoHistorySurvivesRotation(t *testing.T) {
	log := Log{Dir: t.TempDir(), MaxBytes: 1}
	for i := range 3 {
		line, err := EncodeLine(Record{RunID: fmt.Sprint(i), RepoID: "repo"})
		if err != nil {
			t.Fatal(err)
		}
		if err := log.AppendLine(line); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(log.rotatedPath(2)); err != nil {
		t.Fatal(err)
	}
	history, err := log.ReadRepoHistory("repo")
	if err != nil || len(history) != 3 || history[0].RunID != "0" || history[2].RunID != "2" {
		t.Fatalf("got %d records, err=%v", len(history), err)
	}
}
