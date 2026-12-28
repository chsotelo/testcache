package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/chsotelo/testcache/internal/integrate"
)

func TestDoctorScriptShellVerdicts(t *testing.T) {
	root := t.TempDir()
	tcShell := filepath.Join(root, "bin", shellShimName)
	writeFile(t, tcShell, "#!/bin/sh\n", 0o755)
	gone := filepath.Join(root, "gone", shellShimName)

	cases := map[string]struct {
		env    map[string]string
		npmrc  string
		want   doctorLevel
		detail string
	}{
		"nothing configured":          {want: doctorOK, detail: "--global"},
		"installed":                   {env: map[string]string{envScriptShellPnpmRT: tcShell}, npmrc: "script-shell=" + tcShell, want: doctorOK},
		"a custom shell by name":      {env: map[string]string{envScriptShellNpmRT: "bash"}, want: doctorWarn, detail: "not active for npm"},
		"another shell for pnpm":      {env: map[string]string{envScriptShellPnpmRT: "/bin/bash"}, want: doctorWarn, detail: "not active for pnpm"},
		"custom shell in npmrc":       {env: map[string]string{envScriptShellPnpmRT: tcShell}, npmrc: "script-shell=/bin/bash", want: doctorWarn, detail: "not active for npm"},
		"double quoted in npmrc":      {env: map[string]string{envScriptShellPnpmRT: tcShell}, npmrc: `script-shell="` + tcShell + `"`, want: doctorOK},
		"single quoted in npmrc":      {env: map[string]string{envScriptShellPnpmRT: tcShell}, npmrc: "script-shell='" + tcShell + "'", want: doctorOK},
		"npmrc points nowhere":        {npmrc: "script-shell=" + gone, want: doctorFail, detail: "missing"},
		"environment points nowhere":  {env: map[string]string{envScriptShellPnpmRT: gone}, want: doctorFail, detail: "missing"},
		"the environment wins":        {env: map[string]string{envScriptShellNpmRT: tcShell, envScriptShellPnpmRT: tcShell}, npmrc: "script-shell=" + gone, want: doctorOK},
		"a shell name that is absent": {env: map[string]string{envScriptShellNpmRT: "tc-no-such-shell"}, want: doctorFail, detail: "missing"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			if tc.npmrc != "" {
				writeFile(t, filepath.Join(home, ".npmrc"), "; comment\n"+tc.npmrc+"\n", 0o600)
			}
			getenv := func(key string) string {
				if key == envHome {
					return home
				}
				return tc.env[key]
			}
			got := checkScriptShell(doctorScene{getenv: getenv})
			if got.level != tc.want || !strings.Contains(got.detail, tc.detail) {
				t.Fatalf("want %s containing %q, got %+v", tc.want, tc.detail, got)
			}
		})
	}
}

// A preload from another prefix that no longer exists breaks every Node process too.
func TestDoctorFailsOnAnyMissingPreload(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "lib", "testcache", integrate.NodePreloadFile)
	for _, options := range []string{"--require " + gone, "--require=" + gone} {
		env := map[string]string{integrate.EnvNodeOptions: options}
		got := checkNodePreloadActive(installedScene(t, integrate.NodePreloadSource(), env))
		if got.level != doctorFail || !strings.Contains(got.detail, gone) {
			t.Fatalf("%s: got %+v", options, got)
		}
	}
}

// Not activating tc machine-wide is a choice; an activation this shell did not load is not.
func TestDoctorTellsNotActivatedFromNotLoaded(t *testing.T) {
	block := func(extra string) string { return rcBegin + "\n" + extra + rcEnd + "\n" }
	cases := map[string]struct {
		file, content string
		shell, node   doctorLevel
	}{
		"nothing":          {shell: doctorOK, node: doctorOK},
		"full block":       {".zshenv", block("export TC_NODE_PRELOAD='/p'\n"), doctorWarn, doctorWarn},
		"shell only block": {".profile", block(""), doctorWarn, doctorOK},
		"npmrc only":       {".npmrc", "script-shell='/p/bin/tc-shell'\n", doctorOK, doctorOK},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			if tc.file != "" {
				writeFile(t, filepath.Join(home, tc.file), tc.content, 0o600)
			}
			env := map[string]string{envHome: home}
			scene := installedScene(t, integrate.NodePreloadSource(), env)
			if got := checkNodePreloadActive(scene); got.level != tc.node {
				t.Fatalf("node preload: %+v", got)
			}
			if tc.file == ".npmrc" {
				return
			}
			if got := checkScriptShell(scene); got.level != tc.shell {
				t.Fatalf("script shell: %+v", got)
			}
		})
	}
}
