package cache

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const configInputsPrefix = "config-"

// ConfigInputs lists what the Vite main process read while loading the project config in the
// last run: files and env vars tc cannot name without starting Node. They join every base key.
type ConfigInputs struct {
	FormatVersion string   `json:"formatVersion"`
	Key           string   `json:"key"`
	Files         []string `json:"files"`
	// Root is the resolved Vite root, which a config may point away from the project root.
	Root    string   `json:"root,omitempty"`
	EnvDir  string   `json:"envDir,omitempty"`
	EnvKeys []string `json:"envKeys,omitempty"`
	// Projects are the Vitest projects the last run resolved. The next run keys each
	// (project, file) pair against them before it starts Vitest.
	Projects []ConfigProject `json:"projects,omitempty"`
	// RerunTriggers are the resolved forceRerunTriggers; nil means unknown, empty means none.
	RerunTriggers []string `json:"rerunTriggers"`
}

// ConfigProject is one resolved Vitest project: its name, its root and envDir relative to the
// repository (an empty envDir loads no .env file), the hash of the config fields that change a
// result, and why it cannot be cached, if so.
type ConfigProject struct {
	Name       string `json:"name"`
	Root       string `json:"root,omitempty"`
	EnvDir     string `json:"envDir,omitempty"`
	ConfigFile string `json:"configFile,omitempty"`
	ConfigHash string `json:"configHash,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

// ConfigInputsKey identifies the record for one project root, config file and Vite mode. Both
// paths are relative to the repository root, so every checkout of a repository finds it.
// projectName is empty for a suite that declares no projects, which keeps the key identical.
func ConfigInputsKey(projectRoot, configFile, mode, projectName string) string {
	id := projectRoot + "\x00" + configFile + "\x00" + mode
	if projectName != "" {
		id += "\x00" + projectName
	}
	return shortHashHex(id)
}

// LoadConfigInputs loads the record for key, returning nil if missing, corrupt or outdated.
func (s *Store) LoadConfigInputs(key string) *ConfigInputs {
	p := s.configInputsPath(key)
	var rec ConfigInputs
	found, err := readJSON(p, &rec)
	if isCorrupt(err) || (found && (rec.FormatVersion != FormatVersion || rec.Key != key)) {
		_ = os.Remove(p)
		return nil
	}
	if err != nil || !found {
		return nil
	}
	touchIfStale(p, time.Now())
	return &rec
}

// SaveConfigInputs atomically writes the record observed by the latest run.
func (s *Store) SaveConfigInputs(rec ConfigInputs) error {
	rec.FormatVersion = FormatVersion
	if err := writeJSONAtomic(s.configInputsPath(rec.Key), rec); err != nil {
		return fmt.Errorf("save config inputs %s: %w", rec.Key, err)
	}
	return nil
}

func (s *Store) configInputsPath(key string) string {
	return filepath.Join(s.RepoDir, string(subdirMeta), configInputsPrefix+key+string(extJSON))
}
