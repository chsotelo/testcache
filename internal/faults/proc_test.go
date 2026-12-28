package faults_test

import (
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/chsotelo/testcache/internal/lock"
)

const (
	scanEvery = 40 * time.Millisecond
	// groupDeadline is how long a process group may take to die once its tc is gone.
	groupDeadline = 3 * time.Second
)

type process struct {
	pid, ppid, pgid int
	state, command  string
}

func processes() []process {
	out, err := exec.Command("ps", "-A", "-o", "pid=,ppid=,pgid=,state=,command=").Output()
	if err != nil {
		return nil
	}
	var all []process
	for line := range strings.SplitSeq(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 5 {
			continue
		}
		pid, _ := strconv.Atoi(f[0])
		ppid, _ := strconv.Atoi(f[1])
		pgid, _ := strconv.Atoi(f[2])
		all = append(all, process{pid: pid, ppid: ppid, pgid: pgid, state: f[3], command: strings.Join(f[4:], " ")})
	}
	return all
}

// groups remembers every process group seen under one process, so that whatever outlives it
// is still found after the kernel gave it another parent.
type groups struct {
	mu   sync.Mutex
	ids  map[int]bool
	pids map[int]bool
	stop chan struct{}
	once sync.Once
}

func watchGroups(root int) *groups {
	g := &groups{ids: map[int]bool{root: true}, pids: map[int]bool{root: true}, stop: make(chan struct{})}
	go func() {
		tick := time.NewTicker(scanEvery)
		defer tick.Stop()
		for {
			g.scan()
			select {
			case <-g.stop:
				return
			case <-tick.C:
			}
		}
	}()
	return g
}

func (g *groups) scan() {
	all := processes()
	g.mu.Lock()
	defer g.mu.Unlock()
	for grew := true; grew; {
		grew = false
		for _, p := range all {
			if !g.pids[p.pid] && (g.pids[p.ppid] || g.ids[p.pgid]) {
				g.pids[p.pid], g.ids[p.pgid], grew = true, true, true
			}
		}
	}
}

func (g *groups) alive() []process {
	all := processes()
	g.mu.Lock()
	defer g.mu.Unlock()
	var left []process
	for _, p := range all {
		if g.ids[p.pgid] && !strings.HasPrefix(p.state, "Z") {
			left = append(left, p)
		}
	}
	return left
}

// leftovers waits for the groups to die and describes what did not.
func (g *groups) leftovers() string {
	g.scan()
	deadline := time.Now().Add(groupDeadline)
	left := g.alive()
	tick := time.NewTicker(scanEvery)
	defer tick.Stop()
	for len(left) > 0 && time.Now().Before(deadline) {
		<-tick.C
		left = g.alive()
	}
	if len(left) == 0 {
		g.once.Do(func() { close(g.stop) })
		return ""
	}
	var b strings.Builder
	for _, p := range left {
		fmt.Fprintf(&b, "  pid %d pgid %d %.200s\n", p.pid, p.pgid, p.command)
	}
	return b.String()
}

// kill removes what is left of the groups this test started. Once they are known to be gone
// it does nothing: their ids may belong to somebody else by then.
func (g *groups) kill() {
	select {
	case <-g.stop:
		return
	default:
	}
	g.scan()
	for _, p := range g.alive() {
		_ = syscall.Kill(p.pid, syscall.SIGKILL)
	}
	g.once.Do(func() { close(g.stop) })
}

func (p *project) checkLocksFree() {
	p.t.Helper()
	for _, path := range p.files(func(rel string) bool { return strings.HasSuffix(rel, ".lock") }) {
		guard, free, err := lock.TryAcquire(path)
		if err != nil {
			// A read-only cache does not let the lock file be opened for writing.
			continue
		}
		if !free {
			p.t.Fatalf("lock still held: %s", path)
		}
		_ = guard.Release()
	}
}
