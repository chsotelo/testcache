package faults_test

import (
	"math/rand/v2"
	"os"
	"syscall"
	"testing"
	"time"
)

func TestInterrupt(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			parallel(t)
			p := newProject(t)
			marker := p.slowTest(30 * time.Second)

			plain := p.start(p.plainCmd())
			plain.waitFile(marker)
			// A terminal signals the whole group.
			_ = syscall.Kill(-plain.cmd.Process.Pid, sig)
			plainCode := plain.wait().code
			if err := os.Remove(marker); err != nil {
				t.Fatal(err)
			}

			run := p.start(p.tcCmd("vitest", "run"))
			run.waitFile(marker)
			began := time.Now()
			run.signal(sig)
			got := run.wait()
			t.Logf("%v: tc exit %d, plain vitest exit %d, tc stopped in %s", sig, got.code, plainCode, time.Since(began))
			if got.code == 0 {
				t.Fatalf("an interrupted run exited 0\n%s", got.tail())
			}
			p.remove("tests/slow.test.ts")
			p.recovered()
		})
	}
}

// killedRun SIGKILLs tc when when returns, and reports the processes that outlive it.
func killedRun(p *project, when func(*running)) (leftovers string) {
	p.t.Helper()
	run := p.start(p.tcCmd("vitest", "run"))
	when(run)
	run.signal(syscall.SIGKILL)
	leftovers = run.watched.leftovers()
	run.watched.kill()
	run.finished()
	p.checkLocksFree()
	return leftovers
}

// TestKillDuringTests: SIGKILL cannot be handled, so whatever stops Vitest then cannot be
// code that runs in tc.
func TestKillDuringTests(t *testing.T) {
	parallel(t)
	p := newProject(t)
	marker := p.slowTest(8 * time.Second)
	left := killedRun(p, func(r *running) { r.waitFile(marker) })
	p.remove("tests/slow.test.ts")
	p.recovered()
	if left != "" {
		t.Fatalf("Vitest outlives a SIGKILLed tc:\n%s", left)
	}
}

// afterFirstFile returns as soon as the run has stored something under sub, or has ended.
func afterFirstFile(sub string) func(*running) {
	return func(r *running) {
		for {
			if len(r.p.files(inDir(sub))) > 0 {
				return
			}
			select {
			case err := <-r.done:
				r.done <- err
				return
			case <-time.After(time.Millisecond):
			}
		}
	}
}

func TestKillAtRandomMoments(t *testing.T) {
	parallel(t)
	p := newProject(t)
	began := time.Now()
	p.same(0, "cold run")
	cold := time.Since(began)

	rounds := 3
	if long() {
		rounds = 30
	}
	moments := []func(*running){afterFirstFile("deps"), afterFirstFile("entries"), afterFirstFile("meta")}
	for range rounds {
		delay := rand.N(cold)
		moments = append(moments, func(*running) { time.Sleep(delay) })
	}
	orphaned := ""
	for i, when := range moments {
		if err := os.RemoveAll(p.cache); err != nil {
			t.Fatal(err)
		}
		if left := killedRun(p, when); left != "" {
			orphaned = left
		}
		// The half-written cache is read with the source broken first: that is where a
		// partial record would show as a pass.
		restore := p.breakSource()
		p.same(1, "broken source after kill")
		restore()
		p.same(0, "run after kill")
		t.Logf("kill %d/%d ok", i+1, len(moments))
	}
	if orphaned != "" {
		t.Fatalf("Vitest outlives a SIGKILLed tc:\n%s", orphaned)
	}
}
