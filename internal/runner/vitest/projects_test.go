package vitest

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const projectsConfigRel = "projects/projects.config.ts"

// projectsConfigSource is the Vitest config the projects tests write into the fixture copy.
// It is not a committed vitest.config.*: that name is hashed into every suite, and a suite
// without projects must keep the keys it has. Vitest 3 reads the list from test.workspace.
func projectsConfigSource() string {
	list := "projects"
	if strings.HasPrefix(fixtureDirName(), "fixture-vitest3") {
		list = "workspace"
	}
	return `import { defineConfig } from 'vitest/config';
export default defineConfig({
  test: {
    ` + list + `: [
      {
        test: {
          name: 'alpha',
          dir: './projects/alpha',
          include: ['**/*.test.ts', '../shared/**/*.test.ts'],
          setupFiles: ['./projects/alpha/setup.ts'],
          env: { TC_PROJECT_SETUP: 'alpha' },
        },
        define: { __TC_PROJECT__: '"alpha"' },
      },
      {
        test: {
          name: 'beta',
          dir: './projects/beta',
          include: ['**/*.test.ts', '../shared/**/*.test.ts'],
        },
        define: { __TC_PROJECT__: '"beta"' },
      },
      {
        test: {
          name: 'shuffled',
          dir: './projects/shuffled',
          include: ['**/*.test.ts'],
          sequence: { shuffle: true },
        },
      },
    ],
  },
});
`
}

func setupProjectsFixture(t *testing.T) string {
	t.Helper()
	projDir := setupFullFixtureCopy(t)
	// The committed fixture already has these files. Writing them here keeps the test
	// working when the copy predates them, and refreshes the config for the Vitest major.
	writeProjectFile(t, projDir, projectsConfigRel, projectsConfigSource())
	writeProjectFile(t, projDir, "projects/alpha/setup.ts", "(globalThis as any).__tcProjectSetup = process.env.TC_PROJECT_SETUP;\n")
	writeProjectFile(t, projDir, "projects/alpha/src.ts", "export const alphaMark = 'alpha-v1';\n")
	writeProjectFile(t, projDir, "projects/alpha/own.test.ts", "import { expect, it } from 'vitest';\nimport { alphaMark } from './src.js';\nit('reads its own source', () => { expect(alphaMark).toBe('alpha-v1'); });\n")
	writeProjectFile(t, projDir, "projects/beta/src.ts", "export const betaMark = 'beta-v1';\n")
	writeProjectFile(t, projDir, "projects/beta/own.test.ts", "import { expect, it } from 'vitest';\nimport { betaMark } from './src.js';\nit('reads its own source', () => { expect(betaMark).toBe('beta-v1'); });\n")
	writeProjectFile(t, projDir, "projects/shuffled/own.test.ts", "import { expect, it } from 'vitest';\nit('runs in a project tc cannot cache', () => { expect(1).toBe(1); });\n")
	writeProjectFile(t, projDir, "projects/shared/both.test.ts", "import { expect, it } from 'vitest';\ndeclare const __TC_PROJECT__: string;\nit('passes only in alpha', () => { expect(__TC_PROJECT__).toBe('alpha'); });\nit('sees the setup file only in alpha', () => {\n  const seen = (globalThis as any).__tcProjectSetup;\n  if (__TC_PROJECT__ === 'alpha') expect(seen).toBe('alpha');\n  else expect(seen).toBeUndefined();\n});\n")
	return projDir
}

func projectsConfigArgs(extra ...string) []string {
	return append([]string{"--config", projectsConfigRel}, extra...)
}

// plainVitestProjects runs the projects config with Vitest itself and returns the exit code
// and the failing (project, file) pairs, in Vitest's order.
func plainVitestProjects(t *testing.T, projDir string, extra ...string) (int, []string) {
	t.Helper()
	reportPath := filepath.Join(t.TempDir(), "report.json")
	args := []string{"run", "--config", filepath.Join(projDir, filepath.FromSlash(projectsConfigRel)), "--reporter=json", "--outputFile=" + reportPath}
	args = append(args, extra...)
	cmd := exec.Command(filepath.Join(projDir, "node_modules", ".bin", "vitest"), args...)
	cmd.Dir = projDir
	cmd.Env = append(os.Environ(), "TC_DISABLE=1", "NODE_OPTIONS=")
	err := cmd.Run()
	code := 0
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			code = exit.ExitCode()
		} else {
			t.Fatalf("plain vitest: %v", err)
		}
	}
	out, readErr := os.ReadFile(reportPath)
	if readErr != nil {
		t.Fatalf("plain vitest wrote no report: %v", readErr)
	}
	var report struct {
		TestResults []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
		} `json:"testResults"`
	}
	if err := json.Unmarshal(out, &report); err != nil {
		t.Fatalf("plain vitest json: %v\n%s", err, out)
	}
	var failing []string
	for _, r := range report.TestResults {
		if r.Status == "failed" {
			failing = append(failing, r.Name)
		}
	}
	return code, failing
}

// TestVitestProjectsColdThenWarm caches every pair except the project tc cannot represent.
func TestVitestProjectsColdThenWarm(t *testing.T) {
	// With CI set Vitest colors its output, which splits the text compared below.
	t.Setenv("NO_COLOR", "1")
	projDir := setupProjectsFixture(t)
	code, out, _ := runVitestFixture(t, projDir, false, projectsConfigArgs()...)
	if code == 0 {
		t.Fatalf("cold run must fail: shared fails in beta\nout:\n%s", out)
	}
	if !strings.Contains(out, "0 cached") {
		t.Fatalf("cold run cached something:\n%s", out)
	}
	if !strings.Contains(out, "|alpha|") || !strings.Contains(out, "|beta|") {
		t.Fatalf("cold run did not label projects:\n%s", out)
	}

	code, out, _ = runVitestFixture(t, projDir, false, projectsConfigArgs()...)
	if code == 0 {
		t.Fatalf("warm run must still fail: shared fails in beta\nout:\n%s", out)
	}
	// alpha's own file and beta's own file are replayed. The shared file fails in beta, so
	// its path goes to Vitest, which runs it in alpha too: that pair has a stored pass but is
	// run again, never printed twice. shuffled is never cached.
	if !strings.Contains(out, "5 files, 2 cached, 3 run") {
		t.Fatalf("warm run must replay the two pairs whose path no project missed:\n%s", out)
	}
	plainCode, plainFailing := plainVitestProjects(t, projDir)
	if plainCode != code {
		t.Fatalf("exit code %d, plain vitest %d (failing %v)", code, plainCode, plainFailing)
	}
	if len(plainFailing) != 1 || !strings.Contains(plainFailing[0], "both.test.ts") {
		t.Fatalf("plain vitest failing set: %v", plainFailing)
	}
}

// TestVitestProjectsWarmRunsStayCached repeats the same run. Vitest 5 resolves its projects
// while tc's config wrapper loads; what Vite read then was recorded on some runs and not on
// others, and a run that recorded another set of variables missed every file.
func TestVitestProjectsWarmRunsStayCached(t *testing.T) {
	projDir := setupProjectsFixture(t)
	runVitestFixture(t, projDir, false, projectsConfigArgs()...)
	for run := 2; run <= 6; run++ {
		_, out, _ := runVitestFixture(t, projDir, false, projectsConfigArgs()...)
		if !strings.Contains(out, "5 files, 2 cached, 3 run") {
			t.Fatalf("run %d with nothing changed, want 2 cached:\n%s", run, out)
		}
	}
}

// TestVitestProjectSourceEditRerunsOnlyThatProject edits a source one project imports.
func TestVitestProjectSourceEditRerunsOnlyThatProject(t *testing.T) {
	projDir := setupProjectsFixture(t)
	runVitestFixture(t, projDir, false, projectsConfigArgs()...)
	_, warm, _ := runVitestFixture(t, projDir, false, projectsConfigArgs()...)
	if !strings.Contains(warm, "2 cached") {
		t.Fatalf("warm run before the edit:\n%s", warm)
	}

	writeProjectFile(t, projDir, "projects/alpha/src.ts", "export const alphaMark = 'alpha-v2';\n")
	_, out, _ := runVitestFixture(t, projDir, false, projectsConfigArgs()...)
	// alpha/own.test.ts misses and beta/own.test.ts stays cached.
	if !strings.Contains(out, "5 files, 1 cached, 4 run") {
		t.Fatalf("after editing alpha's source, want only beta's own file still cached:\n%s", out)
	}
	if !strings.Contains(out, "|beta|") || !strings.Contains(out, "(cached)") {
		t.Fatalf("beta's own file must stay cached:\n%s", out)
	}
}

// TestVitestProjectConfigEditRerunsThatProject edits one project's define in the shared config file.
func TestVitestProjectConfigEditRerunsThatProject(t *testing.T) {
	projDir := setupProjectsFixture(t)
	runVitestFixture(t, projDir, false, projectsConfigArgs()...)
	_, warm, _ := runVitestFixture(t, projDir, false, projectsConfigArgs()...)
	if !strings.Contains(warm, "2 cached") {
		t.Fatalf("warm run before the config edit:\n%s", warm)
	}

	edited := strings.Replace(projectsConfigSource(), `__TC_PROJECT__: '"alpha"'`, `__TC_PROJECT__: '"other"'`, 1)
	writeProjectFile(t, projDir, projectsConfigRel, edited)
	code, out, _ := runVitestFixture(t, projDir, false, projectsConfigArgs()...)
	if code == 0 {
		t.Fatalf("alpha must now fail too:\n%s", out)
	}
	// The projects are declared inline in one config file. That file is an input of every
	// project, so editing it re-runs all of them: tc cannot tell which project an edit to a
	// shared file reaches, and a stale pass is worse than a second run.
	if !strings.Contains(out, "5 files, 0 cached, 5 run") {
		t.Fatalf("an edit to the shared config file must re-run every project:\n%s", out)
	}
	plainCode, _ := plainVitestProjects(t, projDir)
	if plainCode == 0 {
		t.Fatalf("plain vitest must fail after the config edit too")
	}
	if plainCode != code {
		t.Fatalf("exit code %d, plain vitest %d", code, plainCode)
	}
}

// TestVitestProjectFilterMatchesPlainVitest checks --project a and --project '!a'.
func TestVitestProjectFilterMatchesPlainVitest(t *testing.T) {
	projDir := setupProjectsFixture(t)
	runVitestFixture(t, projDir, false, projectsConfigArgs()...)

	for _, filter := range []string{"alpha", "!alpha"} {
		tcCode, tcOut, _ := runVitestFixture(t, projDir, false, projectsConfigArgs("--project", filter)...)
		plainCode, plainFailing := plainVitestProjects(t, projDir, "--project", filter)
		if tcCode != plainCode {
			t.Fatalf("--project %s: tc exit %d, plain vitest %d\ntc:\n%s", filter, tcCode, plainCode, tcOut)
		}
		if filter == "alpha" && len(plainFailing) != 0 {
			t.Fatalf("--project alpha: plain vitest failed %v", plainFailing)
		}
		if filter == "!alpha" && (len(plainFailing) != 1 || !strings.Contains(plainFailing[0], "both.test.ts")) {
			t.Fatalf("--project !alpha: plain vitest failing set %v", plainFailing)
		}
		if filter == "alpha" && strings.Contains(tcOut, "|beta|") {
			t.Fatalf("--project alpha replayed beta:\n%s", tcOut)
		}
		if filter == "!alpha" && strings.Contains(tcOut, "|alpha|") {
			t.Fatalf("--project !alpha replayed alpha:\n%s", tcOut)
		}
	}
}

// TestVitestUncacheableProjectIsExplained names the project tc ran and did not cache.
func TestVitestUncacheableProjectIsExplained(t *testing.T) {
	projDir := setupProjectsFixture(t)
	runVitestFixture(t, projDir, false, projectsConfigArgs()...)
	entries := mustExplain(t, projDir, projectsConfigArgs()...)
	found := false
	for _, e := range entries {
		if strings.Contains(e.Reason, "shuffle") {
			found = true
		}
	}
	if !found {
		t.Fatalf("explain did not name the uncacheable project: %+v", entries)
	}
}
