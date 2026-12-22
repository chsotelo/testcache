package vitest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"sort"
	"strings"
)

func queryVitestFiles(ctx context.Context, env *runEnv, parsed ParsedArgs, filters []string) ([]listedFile, error) {
	args := []string{"list", "--filesOnly"}
	args = append(args, rootArgs(env.proj)...)
	if env.proj.BaseConfigFile != "" && parsed.ConfigPath != "" {
		args = append(args, "--config", env.proj.BaseConfigFile)
	}
	args = append(args, parsed.DiscoveryFlags...)
	args = append(args, filters...)
	// Last on purpose: --json takes the next word as a file to write the list into.
	args = append(args, "--json")

	cmd := exec.Command(env.proj.VitestBin, args...)
	cmd.Dir = env.proj.RunDir
	// Discovery is tc's own Vitest call: no integration may route it back into tc.
	cmd.Env = buildChildEnv()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := runInProcessGroup(ctx, cmd); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("vitest list stopped: %w", ctx.Err())
		}
		return nil, listError{detail: failureDetail(stderr.String(), stdout.String(), err)}
	}
	return parseVitestListJSON(stdout.Bytes())
}

// rootArgs names the project root to a Vitest that runs in another directory.
func rootArgs(proj ProjectInfo) []string {
	if proj.RunDir == proj.ProjectRoot {
		return nil
	}
	return []string{"--root=" + proj.ProjectRoot}
}

// failureDetail condenses why a Node process of tc's failed.
func failureDetail(stderr, stdout string, err error) string {
	if msg := toolFailureMessage(stderr); msg != "" {
		return msg
	}
	if msg := toolFailureMessage(stdout); msg != "" {
		return msg
	}
	return err.Error()
}

// listError is a failure of `vitest list`. It is a problem of the project (a config that does
// not load, a missing dependency), not of tc: the run goes on as plain Vitest, which reports
// it in its own words.
type listError struct{ detail string }

func (e listError) Error() string { return "vitest list failed: " + e.detail }

const (
	// failureMessageLines is how many lines of a tool's output a failure message keeps.
	failureMessageLines = 3
	// failureMessageBytes caps a failure message, which also goes into the run log.
	failureMessageBytes = 500
)

// toolFailureMessage condenses a failing tool's output into one line: its first lines that
// say something, skipping Node's warnings, their hints and stack frames, which would
// otherwise hide the real cause. Output made only of warnings keeps its first line.
func toolFailureMessage(out string) string {
	var kept []string
	first := ""
	for raw := range strings.SplitSeq(ansiEscape.ReplaceAllString(out, ""), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if first == "" {
			first = line
		}
		if isNoiseLine(line) {
			continue
		}
		if kept = append(kept, line); len(kept) == failureMessageLines {
			break
		}
	}
	msg := strings.Join(kept, "; ")
	if msg == "" {
		msg = first
	}
	if len(msg) > failureMessageBytes {
		msg = msg[:failureMessageBytes] + "..."
	}
	return msg
}

// ansiEscape matches a terminal color or style sequence, which a forced-color run prints.
var ansiEscape = regexp.MustCompile("\x1b\\[[0-9;]*[A-Za-z]")

// isNoiseLine reports a line of Node's warnings, of a stack trace or a Vitest divider.
func isNoiseLine(line string) bool {
	return strings.HasPrefix(line, "(node:") || strings.HasPrefix(line, "(Use `node --trace-") ||
		strings.HasPrefix(line, "at ") || line == "^" || strings.HasPrefix(line, "⎯")
}

// listedFile is one entry of `vitest list --filesOnly --json`. projectName is empty when the
// config declares no projects; the same file in two projects is then two entries.
type listedFile struct {
	File        string `json:"file"`
	ProjectName string `json:"projectName"`
}

func parseVitestListJSON(data []byte) ([]listedFile, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, nil
	}
	var items []listedFile
	if err := json.Unmarshal(trimmed, &items); err != nil {
		idx := bytes.IndexByte(trimmed, '[')
		if idx < 0 || json.Unmarshal(trimmed[idx:], &items) != nil {
			return nil, fmt.Errorf("parse vitest list output: %w", err)
		}
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]listedFile, 0, len(items))
	for _, it := range items {
		if it.File == "" {
			continue
		}
		it.File = resolveRealPath(it.File)
		key := it.ProjectName + "\x00" + it.File
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, it)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ProjectName != out[j].ProjectName {
			return out[i].ProjectName < out[j].ProjectName
		}
		return out[i].File < out[j].File
	})
	return out, nil
}

// listDeclaresProjects reports whether the list names projects. A suite without projects
// omits projectName, and its discovery record stays a flat file list.
func listDeclaresProjects(items []listedFile) bool {
	for _, it := range items {
		if it.ProjectName != "" {
			return true
		}
	}
	return false
}
