package vitest

// noConfigFile stands in the key for a run Vitest does without any config file.
const noConfigFile = "none"

// launchInputs are how Vitest is started: which config, root and directory it gets. They are
// part of every key, like NODE_OPTIONS, which joins it with the environment.
func (e *runEnv) launchInputs() []string {
	cfg := noConfigFile
	if e.proj.BaseConfigFile != "" {
		cfg = relSlashPath(e.proj.RepoRoot, e.proj.BaseConfigFile)
	}
	return []string{
		"tc:config=" + cfg,
		"tc:root=" + relSlashPath(e.proj.RepoRoot, e.proj.ProjectRoot),
		"tc:cwd=" + relSlashPath(e.proj.RepoRoot, e.proj.RunDir),
	}
}

// keyArgs are the launch inputs and the Vitest flags that are part of a test file's key.
func (e *runEnv) keyArgs(parsed ParsedArgs) []string {
	return append(e.launchInputs(), parsed.CacheableFlags...)
}
