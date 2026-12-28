package differential

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
)

// tree is a project rendered from a state: regular files and symbolic links.
type tree struct {
	files map[string]string
	links map[string]string
	// comment lists the modules where a trailing comment must not invalidate anything.
	comment []string
	env     []string
}

// unit is one input kind placed in a project, and the test file that observes it.
type unit struct {
	kind    int
	id      string
	project int
}

// state is everything edits change; unit 0 value of each field is the green project.
type state struct {
	broken   []bool
	form     []int
	mark     []int
	comments map[string]int
	confRev  int
	// gone, renamed and shadowed are edits of any input file, whatever kind rendered it.
	gone, renamed, shadowed map[string]bool
	// envDir moves the env files of a project into a directory of their own.
	envDir []bool
}

func (s state) clone() state {
	return state{
		broken:   slices.Clone(s.broken),
		form:     slices.Clone(s.form),
		mark:     slices.Clone(s.mark),
		comments: maps.Clone(s.comments),
		confRev:  s.confRev,
		gone:     maps.Clone(s.gone),
		renamed:  maps.Clone(s.renamed),
		shadowed: maps.Clone(s.shadowed),
		envDir:   slices.Clone(s.envDir),
	}
}

type project struct {
	units    []unit
	projects int // 0 means no test.projects
	extends  []bool
	// paths gives every project a config file of its own, named by a glob.
	paths bool
}

func (p project) base(i int) string {
	if p.projects == 0 {
		return ""
	}
	return fmt.Sprintf("p%d/", i+1)
}

// fragment collects what the units of one project add to shared files.
type fragment struct {
	define, alias, testEnv      map[string]string
	setup, globalSetup, loadEnv []string
	environment                 string
	imports                     []string
	dotenv                      map[string][]string
	compiler                    map[string]any
	envDir                      string
}

func newFragment() *fragment {
	return &fragment{
		define: map[string]string{}, alias: map[string]string{}, testEnv: map[string]string{},
		dotenv: map[string][]string{}, compiler: map[string]any{},
	}
}

func (p project) render(s state) tree {
	t := tree{files: map[string]string{}, links: map[string]string{}}
	frags := make([]*fragment, max(p.projects, 1))
	for i := range frags {
		frags[i] = newFragment()
	}
	for i, u := range p.units {
		c := &unitCtx{
			id: u.id, base: p.base(u.project), broken: s.broken[i], form: s.form[i],
			tree: &t, frag: frags[u.project],
		}
		kinds[u.kind].render(c)
		t.files[c.base+"tests/"+u.id+".test.ts"] = withMark(c.test, s.mark[i])
	}
	for i := range frags {
		if s.envDir[i] {
			frags[i].envDir = "envs/"
		}
	}
	p.renderShared(&t, frags, s.confRev)
	for path, n := range s.comments {
		if content, ok := t.files[path]; ok {
			t.files[path] = fmt.Sprintf("%s// comment %d\n", content, n)
		}
	}
	s.disturb(&t)
	sort.Strings(t.comment)
	return t
}

// disturb applies the edits no kind knows about. Plain Vitest says what they do.
func (s state) disturb(t *tree) {
	for _, path := range sortedKeys(s.shadowed) {
		if content, ok := t.files[path]; ok && s.shadowed[path] {
			other := strings.TrimSuffix(path, ".ts") + ".js"
			if _, taken := t.files[other]; !taken {
				t.files[other] = strings.ReplaceAll(content, "g-", "b-")
			}
		}
	}
	for _, path := range sortedKeys(s.renamed) {
		if content, ok := t.files[path]; ok && s.renamed[path] {
			t.files[path+"x"] = content
			delete(t.files, path)
		}
	}
	for path, gone := range s.gone {
		if gone {
			delete(t.files, path)
		}
	}
	t.comment = slices.DeleteFunc(t.comment, func(p string) bool { _, ok := t.files[p]; return !ok })
}

// inputs lists the files a generic edit may target: everything but tests and root files.
func (t tree) inputs(suffix string) []string {
	var out []string
	for _, p := range sortedKeys(t.files) {
		if strings.HasSuffix(p, suffix) && strings.Contains(p, "/") && !strings.Contains(p, "tests/") && !strings.HasSuffix(p, projectConfigName) {
			out = append(out, p)
		}
	}
	return out
}

// withMark turns the first test of a file into a skipped or exclusive one.
func withMark(test string, mark int) string {
	name := []string{"", ".skip", ".only"}[mark]
	for _, call := range []string{"it", "test"} {
		if at := strings.Index(test, "\n"+call); at >= 0 && name != "" {
			at += len(call) + 1
			return test[:at] + name + test[at:]
		}
	}
	return test
}

const projectConfigName = "vitest.config.ts"

// configHeader starts a config file; up leads from its directory to the one the paths of
// projectConfig are relative to.
func configHeader(imports []string, up string) string {
	return "import { fileURLToPath } from 'node:url';\nimport { loadEnv } from 'vite';\nimport { defineConfig } from 'vitest/config';\n" +
		strings.ReplaceAll(strings.Join(imports, ""), "from './", "from './"+up) +
		"const at = (p) => fileURLToPath(new URL('./" + up + "' + p, import.meta.url));\n" +
		"export default defineConfig(({ mode }) => ({\n"
}

func (p project) renderShared(t *tree, frags []*fragment, confRev int) {
	var imports []string
	for i, f := range frags {
		base := p.base(i)
		imports = append(imports, f.imports...)
		for name, lines := range f.dotenv {
			t.files[base+f.envDir+name] = strings.Join(lines, "\n") + "\n"
		}
		if len(f.compiler) > 0 {
			data, _ := json.Marshal(map[string]any{"compilerOptions": f.compiler})
			t.files[base+"tsconfig.json"] = string(data) + "\n"
		}
	}
	var b strings.Builder
	switch {
	case p.projects == 0:
		b.WriteString(configHeader(imports, "") + p.projectConfig(0, frags[0], confRev))
	case p.paths:
		for i, f := range frags {
			t.files[p.base(i)+projectConfigName] = configHeader(f.imports, "../") + p.projectConfig(i, f, confRev) + "}));\n"
		}
		b.WriteString(configHeader(nil, "") + "  test: { projects: ['p*/" + projectConfigName + "'] },\n")
	default:
		b.WriteString(configHeader(imports, "") + "  test: { projects: [\n")
		for i, f := range frags {
			fmt.Fprintf(&b, "  { extends: %t,\n%s  },\n", p.extends[i], p.projectConfig(i, f, confRev))
		}
		b.WriteString("  ] },\n")
	}
	b.WriteString("}));\n")
	t.files[projectConfigName] = b.String()
	t.files["package.json"] = `{"name":"diff","private":true,"type":"module"}` + "\n"
}

func (p project) projectConfig(i int, f *fragment, confRev int) string {
	base := p.base(i)
	define := maps.Clone(f.define)
	var b strings.Builder
	for _, key := range f.loadEnv {
		define["__"+key+"__"] = fmt.Sprintf("JSON.stringify(loadEnv(mode, at('./%s%s'), 'APPX_').%s ?? '')", base, f.envDir, key)
	}
	b.WriteString("  define: {")
	for _, k := range sortedKeys(define) {
		fmt.Fprintf(&b, " %s: %s,", k, define[k])
	}
	b.WriteString(" },\n")
	if f.envDir != "" {
		fmt.Fprintf(&b, "  envDir: at('./%s%s'),\n", base, f.envDir)
	}
	b.WriteString("  resolve: { alias: {")
	for _, k := range sortedKeys(f.alias) {
		fmt.Fprintf(&b, " '%s': at('%s'),", k, f.alias[k])
	}
	b.WriteString(" } },\n  test: {\n")
	if p.projects > 0 {
		fmt.Fprintf(&b, "    name: 'proj%d', root: at('./%s'),\n", i+1, base)
	}
	fmt.Fprintf(&b, "    include: ['tests/**/*.test.ts'], testTimeout: %d,\n", 5000+confRev)
	writeList(&b, "setupFiles", f.setup)
	writeList(&b, "globalSetup", f.globalSetup)
	if f.environment != "" {
		fmt.Fprintf(&b, "    environment: at('%s'),\n", f.environment)
	}
	b.WriteString("    env: {")
	for _, k := range sortedKeys(f.testEnv) {
		fmt.Fprintf(&b, " %s: '%s',", k, f.testEnv[k])
	}
	b.WriteString(" },\n  },\n")
	return b.String()
}

func writeList(b *strings.Builder, key string, paths []string) {
	if len(paths) == 0 {
		return
	}
	fmt.Fprintf(b, "    %s: [", key)
	for _, p := range paths {
		fmt.Fprintf(b, "at('%s'), ", p)
	}
	b.WriteString("],\n")
}

func sortedKeys[V any](m map[string]V) []string {
	return slices.Sorted(maps.Keys(m))
}
