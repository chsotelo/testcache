package vitest

import (
	"os"
	"syscall"
	"unsafe"

	"github.com/chsotelo/testcache/internal/fingerprint"
)

// stdinIsTerminal is what Node calls process.stdin.isTTY. A variable so tests can set it:
// /dev/null is a character device too, so only the terminal ioctl tells them apart.
var stdinIsTerminal = func() bool {
	var termios syscall.Termios
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, os.Stdin.Fd(), ioctlGetTermios, uintptr(unsafe.Pointer(&termios)))
	return errno == 0
}

// agentEnvVars are the variables by which std-env, and so Vitest 4 and later, recognises a
// coding agent. It then runs once even on a terminal.
var agentEnvVars = []string{
	"AI_AGENT", "CLAUDECODE", "CLAUDE_CODE", "REPL_ID", "GEMINI_CLI", "CODEX_SANDBOX", "CODEX_THREAD_ID",
	"OPENCODE", "AUGMENT_AGENT", "GOOSE_PROVIDER", "JUNIE_DATA", "JUNIE_SHIM_PATH", "COPILOT_AGENT",
	"COPILOT_CLI", "CURSOR_AGENT",
}

// vitestWouldWatch reports whether plain Vitest would stay in watch mode: no run, --run or
// --watch=false, a terminal on stdin, no CI and, from Vitest 4, no coding agent. When in
// doubt it says yes: handing the run to Vitest is never wrong. A CI known only by its
// provider's variables is therefore treated as none.
func vitestWouldWatch(parsed ParsedArgs, workDir string) bool {
	if parsed.SawRun || parsed.WatchOff || !stdinIsTerminal() {
		return false
	}
	if ci := os.Getenv("CI"); ci != "" && ci != "false" {
		return false
	}
	for _, name := range agentEnvVars {
		if os.Getenv(name) != "" {
			// Vitest 3 does not look for agents: it watches.
			return vitestVersionIsBefore4(workDir, parsed.RootDir)
		}
	}
	return true
}

func vitestVersionIsBefore4(workDir, rootDir string) bool {
	root := resolveProjRootHint(workDir, rootDir)
	tools, err := resolveVitestTooling(root, fingerprint.FindRepoRoot(root))
	return err != nil || majorBit(tools.vitestVersion) == majorV3
}
