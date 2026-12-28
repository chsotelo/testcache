package faults_test

import (
	"os/exec"
	"testing"
)

// crashRun runs cmd without requiring that nothing survives it: Vitest itself (3.x) can
// leave a worker behind when another one crashes, with or without tc. It is logged and killed.
func crashRun(p *project, cmd *exec.Cmd) result {
	p.t.Helper()
	run := p.start(cmd)
	res := run.finished()
	if left := run.watched.leftovers(); left != "" {
		p.t.Logf("left alive after %v:\n%s", cmd.Args, left)
		run.watched.kill()
	}
	p.checkLocksFree()
	return res
}

func TestWorkerCrashAndHang(t *testing.T) {
	cases := []struct {
		name, body string
		env        []string
	}{
		{name: "process.exit", body: `it('exits', () => { process.exit(0); });`},
		{name: "abort", body: `it('aborts', () => { process.abort(); });`},
		{name: "kill own worker", body: `it('dies', () => { process.kill(process.pid, 'SIGKILL'); });`},
		{
			name: "out of memory",
			body: `it('grows', () => { const keep = []; for (;;) keep.push(new Array(1e5).fill(keep.length)); });`,
			env:  []string{"NODE_OPTIONS=--max-old-space-size=128"},
		},
		{name: "timeout", body: `it('hangs', () => new Promise(() => {}), 500);`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			parallel(t)
			p := newProject(t)
			p.env = append(p.env, c.env...)
			p.write("tests/crash.test.ts", "import { it } from 'vitest';\n"+c.body+"\n")
			plain := crashRun(p, p.plainCmd())
			if plain.code == 0 {
				t.Fatalf("the case does not make plain vitest fail\n%s", plain.tail())
			}
			for _, what := range []string{"cold", "warm"} {
				if got := crashRun(p, p.tcCmd("vitest", "run")); got.code != plain.code {
					t.Fatalf("%s run with a crashing test: tc exit %d, plain vitest exit %d\n%s", what, got.code, plain.code, got.tail())
				}
			}
			p.remove("tests/crash.test.ts")
			p.recovered()
		})
	}
}
