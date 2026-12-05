package vitest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os/exec"
	"sort"
	"strings"

	"github.com/chsotelo/testcache/internal/cache"
)

func computeDiscoveryKey(env *runEnv, parsed ParsedArgs, candidates []string) string {
	h := sha256.New()
	writeHashField(h, "fmt", cache.FormatVersion)
	writeHashField(h, "projRoot", relSlashPath(env.proj.RepoRoot, env.proj.ProjectRoot))
	writeHashField(h, "vitestVer", env.proj.VitestVersion)
	writeHashField(h, "nodeVer", env.nodeVer)
	for _, pf := range env.proj.ProjectFiles {
		writeHashField(h, "projFile", pf.Path+"\x00"+pf.Hash)
	}
	for _, f := range parsed.DiscoveryFlags {
		writeHashField(h, "flag", f)
	}
	for _, ep := range env.envPairs {
		if ep.Set {
			writeHashField(h, "env1", ep.Key+"="+ep.Value)
		} else {
			writeHashField(h, "env0", ep.Key)
		}
	}
	for _, c := range candidates {
		writeHashField(h, "cand", relSlashPath(env.proj.ProjectRoot, c))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func queryVitestFiles(ctx context.Context, env *runEnv, parsed ParsedArgs) ([]listedFile, error) {
	args := []string{"list", "--filesOnly", "--json"}
	if env.proj.BaseConfigFile != "" && parsed.ConfigPath != "" {
		args = append(args, "--config", env.proj.BaseConfigFile)
	}
	args = append(args, parsed.DiscoveryFlags...)

	cmd := exec.Command(env.proj.VitestBin, args...)
	cmd.Dir = env.proj.ProjectRoot
	// Discovery is tc's own Vitest call: no integration may route it back into tc.
	cmd.Env = buildChildEnv()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := runInProcessGroup(ctx, cmd); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if msg != "" {
			return nil, fmt.Errorf("vitest list failed: %s", firstLine(msg))
		}
		return nil, fmt.Errorf("vitest list failed: %w", err)
	}
	return parseVitestListJSON(stdout.Bytes())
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
