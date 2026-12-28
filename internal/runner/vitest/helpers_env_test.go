package vitest

import (
	"os"
	"testing"
)

// Vitest hides the names of passing files from a coding agent, and the tests read them from
// plain Vitest and from tc alike.
func TestMain(m *testing.M) {
	for _, name := range agentEnvVars {
		_ = os.Unsetenv(name)
	}
	os.Exit(m.Run())
}
