package differential

import (
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	defaultSeeds = 2
	defaultSteps = 6
)

func envInt(name string, fallback int) int {
	if n, err := strconv.Atoi(os.Getenv(name)); err == nil {
		return n
	}
	return fallback
}

// TestDifferential replays TC_DIFF_SEED, or runs TC_DIFF_SEEDS seeds from TC_DIFF_FIRST.
func TestDifferential(t *testing.T) {
	first, count := envInt("TC_DIFF_FIRST", 1), envInt("TC_DIFF_SEEDS", defaultSeeds)
	if seed := envInt("TC_DIFF_SEED", 0); seed != 0 {
		first, count = seed, 1
	} else if testing.Short() {
		t.Skip("end-to-end")
	}
	for seed := first; seed < first+count; seed++ {
		t.Run(fmt.Sprintf("seed=%d", seed), func(t *testing.T) { runSeed(t, uint64(seed)) })
	}
}

type run struct {
	t       *testing.T
	rng     *rand.Rand
	seed    uint64
	box     *sandbox
	project project
	state   state
	history []state
	tree    tree
	steps   []string
	// compared and red count the invocations checked and those where Vitest failed.
	compared, red int
}

// generate picks a project of 4 to 10 units over 0, 2 or 3 Vitest projects.
func generate(rng *rand.Rand) project {
	p := project{projects: []int{0, 0, 2, 3}[rng.IntN(4)]}
	for range p.projects {
		p.extends = append(p.extends, rng.IntN(2) == 0)
	}
	p.paths = p.projects > 0 && rng.IntN(3) == 0
	used := map[string]bool{}
	skip := strings.Split(os.Getenv("TC_DIFF_SKIP_KINDS"), ",")
	for want := 4 + rng.IntN(5); len(p.units) < want; {
		u := unit{kind: rng.IntN(len(kinds)), id: fmt.Sprintf("u%d", len(p.units)), project: rng.IntN(max(p.projects, 1))}
		// Every project needs a test file, or Vitest fails it: the first units cover them.
		if len(p.units) < p.projects {
			u.project = len(p.units)
		}
		name := kinds[u.kind].name
		if slices.Contains(skip, name) {
			continue
		}
		if singleton[name] {
			key := fmt.Sprint(name, u.project)
			if used[key] {
				continue
			}
			used[key] = true
		}
		p.units = append(p.units, u)
	}
	return p
}

func runSeed(t *testing.T, seed uint64) {
	rng := rand.New(rand.NewPCG(seed, 0x7c))
	p := generate(rng)
	s := state{
		comments: map[string]int{}, envDir: make([]bool, max(p.projects, 1)),
		gone: map[string]bool{}, renamed: map[string]bool{}, shadowed: map[string]bool{},
	}
	for _, u := range p.units {
		s.broken = append(s.broken, false)
		s.form = append(s.form, rng.IntN(kinds[u.kind].forms))
		s.mark = append(s.mark, 0)
	}
	r := &run{t: t, rng: rng, seed: seed, box: newSandbox(t), project: p, state: s}
	r.note("project: vitest projects=%d extends=%v paths=%t units=%s", p.projects, p.extends, p.paths, r.describe())
	r.apply()
	r.compareWhole(false)
	if green := r.box.vitest(t, r.tree.env, wholeArgs); green.code != 0 {
		r.fail("harness bug: the initial project must be green\n" + green.output)
	}
	for step := range envInt("TC_DIFF_STEPS", defaultSteps) {
		r.history = append(r.history, r.state.clone())
		what, mustHit := r.edit()
		r.note("step %d: %s", step+1, what)
		r.apply()
		if !mustHit {
			r.variant()
		}
		r.compareWhole(mustHit)
	}
	t.Logf("%d comparisons, %d with a red suite, %s", r.compared, r.red, strings.Join(r.steps, "; "))
}

func (r *run) describe() string {
	var parts []string
	for i, u := range r.project.units {
		parts = append(parts, fmt.Sprintf("%s:%s/form%d@p%d", u.id, kinds[u.kind].name, r.state.form[i], u.project+1))
	}
	return strings.Join(parts, " ")
}

func (r *run) note(format string, args ...any) {
	r.steps = append(r.steps, fmt.Sprintf(format, args...))
}

func (r *run) apply() {
	next := r.project.render(r.state)
	r.box.sync(r.t, r.tree, next)
	r.tree = next
}

// edit changes the state and reports whether tc must answer the change from the cache.
func (r *run) edit() (string, bool) {
	i := r.rng.IntN(len(r.project.units))
	u := r.project.units[i]
	name := u.id + ":" + kinds[u.kind].name
	switch roll := r.rng.IntN(120); {
	case roll >= 100:
		return r.disturbance(), false
	case roll < 55:
		// Repairs what is red about as often as it breaks something.
		var red []int
		for j, b := range r.state.broken {
			if b {
				red = append(red, j)
			}
		}
		if len(red) > 0 && r.rng.IntN(3) != 0 {
			i = red[r.rng.IntN(len(red))]
			u = r.project.units[i]
			name = u.id + ":" + kinds[u.kind].name
		}
		r.state.broken[i] = !r.state.broken[i]
		return fmt.Sprintf("set %s form%d broken=%t", name, r.state.form[i], r.state.broken[i]), false
	case roll < 67:
		r.state.form[i] = r.rng.IntN(kinds[u.kind].forms)
		return fmt.Sprintf("relayout %s to form%d (broken=%t)", name, r.state.form[i], r.state.broken[i]), false
	case roll < 74 && len(r.tree.comment) > 0:
		path := r.tree.comment[r.rng.IntN(len(r.tree.comment))]
		r.state.comments[path]++
		return "comment only in " + path, true
	case roll < 79:
		paths := sortedKeys(r.tree.files)
		path := paths[r.rng.IntN(len(paths))]
		data := []byte(r.tree.files[path])
		mustDo(r.t, os.WriteFile(r.box.dir+"/"+path, data, 0o644))
		return "touch without change " + path, true
	case roll < 87:
		n := r.rng.IntN(len(r.history))
		r.state = r.history[n].clone()
		return fmt.Sprintf("revert to the state before step %d", n+1), false
	case roll < 95:
		if r.state.mark[i] != 0 {
			r.state.mark[i] = 0
		} else {
			r.state.mark[i] = 1 + r.rng.IntN(2)
		}
		return fmt.Sprintf("mark %s %s", name, []string{"none", "skip", "only"}[r.state.mark[i]]), false
	case roll < 98:
		j := r.rng.IntN(len(r.state.envDir))
		r.state.envDir[j] = !r.state.envDir[j]
		return fmt.Sprintf("envDir of project %d = %t", j+1, r.state.envDir[j]), false
	default:
		r.state.confRev++
		return "edit config testTimeout", false
	}
}

// disturbance undoes one of the generic edits in force, or adds one: a deleted input, a .ts
// module renamed to .tsx, or a .js file beside a .ts one.
func (r *run) disturbance() string {
	sets := []map[string]bool{r.state.gone, r.state.renamed, r.state.shadowed}
	verbs := []string{"delete", "rename to .tsx", "shadow with .js"}
	i := r.rng.IntN(len(sets))
	for _, path := range sortedKeys(sets[i]) {
		if sets[i][path] && r.rng.IntN(3) != 0 {
			delete(sets[i], path)
			return "undo " + verbs[i] + " " + path
		}
	}
	paths := r.tree.inputs([]string{"", ".ts", ".ts"}[i])
	if len(paths) == 0 {
		r.state.confRev++
		return "edit config testTimeout"
	}
	path := paths[r.rng.IntN(len(paths))]
	sets[i][path] = true
	return verbs[i] + " " + path
}

var wholeArgs = []string{"run", "--reporter=default"}

// variant compares one narrower invocation before the whole suite warms the cache again.
func (r *run) variant() {
	i := r.rng.IntN(len(r.project.units))
	u := r.project.units[i]
	file := r.project.base(u.project) + "tests/" + u.id + ".test.ts"
	switch r.rng.IntN(6) {
	case 0:
		r.compare("one file", append(slices.Clone(wholeArgs), file))
	case 1:
		if r.project.projects > 0 {
			r.compare("--project", append(slices.Clone(wholeArgs), fmt.Sprintf("--project=proj%d", u.project+1)))
		}
	case 2:
		var got, want []result
		for _, shard := range []string{"--shard=1/2", "--shard=2/2"} {
			args := append(slices.Clone(wholeArgs), shard)
			got = append(got, r.box.tc(r.t, r.tree.env, args))
			want = append(want, r.box.vitest(r.t, r.tree.env, args))
		}
		r.judge("shards 1/2 + 2/2", got, want)
	case 3:
		sources := r.tree.comment
		if len(sources) == 0 {
			return
		}
		src := sources[r.rng.IntN(len(sources))]
		r.compare("related "+src, []string{"related", "--run", "--reporter=default", "--passWithNoTests", src})
	}
}

func (r *run) compare(label string, args []string) {
	r.judge(label, []result{r.box.tc(r.t, r.tree.env, args)}, []result{r.box.vitest(r.t, r.tree.env, args)})
}

func (r *run) judge(label string, got, want []result) {
	r.t.Helper()
	green := func(results []result) bool {
		return !slices.ContainsFunc(results, func(x result) bool { return x.code != 0 })
	}
	wantFail, gotFail := failures(want...), failures(got...)
	r.compared++
	if !green(want) {
		r.red++
	}
	var verdict string
	switch {
	case green(got) && !green(want):
		verdict = "FALSE PASS"
	case !green(got) && green(want):
		verdict = "tc FAILS where Vitest passes"
	// A Vitest that failed before running any test says nothing about which would fail. With
	// --shard it runs the globalSetup of every project, tc only that of the files it runs.
	case !slices.Equal(wantFail, gotFail) && (green(want) || len(wantFail) > 0):
		verdict = "DIFFERENT FAILING SET"
	default:
		return
	}
	r.fail(fmt.Sprintf("%s [%s]\ntc failing: %v\nvitest failing: %v\n--- tc ---\n%s\n--- vitest ---\n%s",
		verdict, label, gotFail, wantFail, outputs(got), outputs(want)))
}

func outputs(results []result) string {
	var b strings.Builder
	for _, r := range results {
		fmt.Fprintf(&b, "(exit %d)\n%s\n", r.code, r.output)
	}
	return b.String()
}

// compareWhole compares the full suite, then requires a second run to replay every pass.
func (r *run) compareWhole(mustHit bool) {
	first := r.box.tc(r.t, r.tree.env, wholeArgs)
	plain := r.box.vitest(r.t, r.tree.env, wholeArgs)
	r.judge("whole suite", []result{first}, []result{plain})
	if mustHit {
		r.requireHits("first run after an edit that changes nothing", first, failures(plain))
	}
	second := r.box.tc(r.t, r.tree.env, wholeArgs)
	r.judge("second run", []result{second}, []result{plain})
	r.requireHits("second run without edits", second, failures(plain))
}

// uncacheable are the reasons tc may give for running a passing file again.
var uncacheable = []string{"spawned a process", "network access", "isolate"}

func (r *run) requireHits(label string, got result, failing []string) {
	_, ran, ok := ranCount(got)
	if got.code != 0 && len(failing) == 0 {
		return
	}
	if ok && ran <= len(failing) {
		return
	}
	explain := r.box.exec(r.t, r.tree.env, tcBinary, "explain")
	var lost []string
	for _, line := range strings.Split(explain.output, "\n") {
		if !strings.Contains(line, "not cached") || strings.Contains(line, "previous run failed") {
			continue
		}
		if !slices.ContainsFunc(uncacheable, func(s string) bool { return strings.Contains(line, s) }) {
			lost = append(lost, line)
		}
	}
	if ok && len(lost) <= len(failing) {
		return
	}
	r.fail(fmt.Sprintf("LOST HIT [%s]: %d run, %d failing %v\n--- explain ---\n%s\n--- tc ---\n%s",
		label, ran, len(failing), failing, explain.output, got.output))
}

func (r *run) fail(verdict string) {
	r.t.Helper()
	var files strings.Builder
	for _, p := range sortedKeys(r.tree.files) {
		fmt.Fprintf(&files, "=== %s\n%s\n", p, r.tree.files[p])
	}
	for _, p := range sortedKeys(r.tree.links) {
		fmt.Fprintf(&files, "=== %s -> %s\n", p, r.tree.links[p])
	}
	r.t.Fatalf("seed %d (%s): %s\n\nreplay: TC_DIFF_SEED=%d TC_TEST_FIXTURE=%s go test -run TestDifferential ./internal/differential\nsteps:\n  %s\nenv: %v\nkept tree: %s\n%s",
		r.seed, r.box.fixture, verdict, r.seed, r.box.fixture, strings.Join(r.steps, "\n  "), r.tree.env, r.box.keep(r.seed), files.String())
}
