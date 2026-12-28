package vitest

import (
	"regexp"
	"strings"
)

type tcRunnerFlag string

const (
	tcFlagNoCache      tcRunnerFlag = "--no-cache"
	tcFlagNoRevalidate tcRunnerFlag = "--no-revalidate"
	subcommandRun      tcRunnerFlag = "run"
	subcommandRelated  tcRunnerFlag = "related"
	// argsTerminator ends the options: Vitest ignores everything after a bare "--".
	argsTerminator tcRunnerFlag = "--"
)

// ParsedArgs captures parsed Vitest CLI options and positional filters.
type ParsedArgs struct {
	ConfigPath    string
	RootDir       string
	Mode          string
	HasReporter   bool
	HasMaxWorkers bool
	BypassCache   bool
	// BypassReason says which word made tc leave the run to Vitest.
	BypassReason string
	NoCache      bool
	NoRevalidate bool
	Positionals  []string
	// SawRun is `run` or `--run`, WatchOff is `--watch=false`: either one makes Vitest run once.
	SawRun   bool
	WatchOff bool
	// FullReport is set when a report is written to a file or a machine reads it, so it must
	// list every file, replayed or not.
	FullReport bool
	// Related is `vitest related <sources> --run`: the tests to run are the ones that import a
	// source, and the positionals are those sources instead of test filters.
	Related        bool
	RelatedSources []string
	// Changed is `--changed [since]`, which Vitest runs as `related` with the files git reports
	// as changed. tc lists those files itself (see changedFiles) and takes the related path; a
	// custom vcsProvider in the config is not consulted.
	Changed      bool
	ChangedSince string
	// Shard is `--shard <index>/<count>`, which tc applies itself to the full file list (see
	// ownedByShard); it is neither passed to Vitest nor part of a cache key.
	Shard          shardSpec
	ForwardFlags   []string
	CacheableFlags []string
	DiscoveryFlags []string
	// majors are the Vitest majors that know every option given.
	majors majorSet
}

// lineFilter is "file:12" or "file:12-20": Vitest then runs only part of the file.
var lineFilter = regexp.MustCompile(`:\d+(-\d+)?$`)

func (p *ParsedArgs) bypass(reason string) {
	if !p.BypassCache {
		p.BypassCache, p.BypassReason = true, reason
	}
}

// supports reports whether this Vitest version has every option given.
func (p *ParsedArgs) supports(vitestVersion string) bool {
	return p.majors&majorBit(vitestVersion) != 0
}

// argScan is what ParseArgs remembers between words.
type argScan struct {
	args          []string
	next          int
	sawSubcommand bool
	seen          map[string]bool
}

// ParseArgs reads the arguments the way Vitest's own parser (cac) does, separating tc's
// flags, the subcommand, the config and root overrides and the test filters.
func ParseArgs(args []string) ParsedArgs {
	out := ParsedArgs{Mode: "test", majors: majorsAll}
	scan := argScan{args: args, seen: map[string]bool{}}
	for scan.next < len(args) {
		word := args[scan.next]
		scan.next++
		if word == string(argsTerminator) {
			break
		}
		switch {
		case word == string(tcFlagNoCache):
			out.NoCache = true
		case word == string(tcFlagNoRevalidate):
			out.NoRevalidate = true
		case len(word) > 1 && word[0] == '-':
			scan.flag(&out, word)
		default:
			scan.word(&out, word)
		}
	}
	out.settle()
	return out
}

func (p *ParsedArgs) settle() {
	for _, filter := range p.Positionals {
		if lineFilter.MatchString(filter) {
			p.bypass("a file:line filter runs part of a file")
		}
	}
	if p.Changed {
		// Vitest narrows the filtered files to the affected ones; tc's related path takes no
		// filters, and `related --changed` is not a combination tc models.
		if p.Related || len(p.Positionals) > 0 {
			p.bypass("--changed with filters or related")
		}
		p.Related = true
	}
	// Without run or --run, `vitest related` and `--changed` watch on a terminal: leave them
	// to Vitest.
	// Vitest shards the related files; tc would shard before it knows which those are.
	if p.Related && p.Shard.active() {
		p.bypass("--shard with related or --changed")
	}
	if p.Related && !p.SawRun {
		p.bypass("related and --changed without --run")
	}
}

// word takes a positional: the first one may name the subcommand.
func (s *argScan) word(out *ParsedArgs, word string) {
	if !s.sawSubcommand {
		s.sawSubcommand = true
		switch word {
		case string(subcommandRun):
			out.SawRun = true
			return
		case string(subcommandRelated):
			out.Related = true
			return
		case "watch", "dev", "bench", "list", "typecheck", "init", "doctor", "complete":
			out.bypass("the " + word + " subcommand")
			return
		}
	}
	if out.Related {
		out.RelatedSources = append(out.RelatedSources, word)
		return
	}
	out.Positionals = append(out.Positionals, word)
}

// flagWord is one option as given.
type flagWord struct {
	name, val string
	// words are the arguments that spelled it, forwarded to Vitest as they are.
	words   []string
	negated bool
}

func (s *argScan) flag(out *ParsedArgs, word string) {
	f, spec, ok := s.readFlag(word)
	if !ok {
		out.bypass("tc does not model " + word)
		// The next word may be the unknown option's value: it must not be read as a filter.
		return
	}
	if s.seen[f.name] && !spec.repeats {
		out.bypass(word + " is given twice")
	}
	s.seen[f.name] = true
	out.majors &= spec.majors
	if strings.HasPrefix(word, "-p") {
		// Vitest has the -p alias of --project from version 5 on.
		out.majors &= majorV5
	}
	applyFlag(out, f, spec)
}

// readFlag splits one option off the argument list, consuming its value.
func (s *argScan) readFlag(word string) (flagWord, optSpec, bool) {
	spelled, val, hasEq := strings.Cut(word, "=")
	f := flagWord{words: []string{word}, val: val}
	switch {
	case strings.HasPrefix(spelled, "--no-"):
		f.name, f.negated = camelCaseOption(spelled[len("--no-"):]), true
	case strings.HasPrefix(spelled, "--"):
		f.name = camelCaseOption(spelled[2:])
	default:
		f.name = shortOptions[spelled[1:]]
	}
	// --outputFile.<reporter>=<path> is the per-reporter form of --outputFile.
	if strings.HasPrefix(f.name, "outputFile.") {
		f.name = "outputFile"
	}
	spec, ok := vitestOptions[f.name]
	// "--changed=" is read by applyChanged.
	if !ok || (hasEq && val == "" && f.name != "changed") {
		return f, spec, false
	}
	if f.negated {
		f.val = "false"
		return f, spec, spec.kind == optBool && !hasEq
	}
	if !hasEq && s.next < len(s.args) && s.takes(spec, s.args[s.next]) {
		f.val = s.args[s.next]
		f.words = append(f.words, f.val)
		s.next++
		hasEq = true
	}
	switch spec.kind {
	case optValue:
		return f, spec, hasEq
	case optBool:
		if !hasEq {
			f.val = "true"
		}
		return f, spec, f.val == "true" || f.val == "false"
	default:
		return f, spec, true
	}
}

// takes reports whether the word after an option is that option's value.
func (s *argScan) takes(spec optSpec, next string) bool {
	if spec.kind == optBool {
		return next == "true" || next == "false"
	}
	return !strings.HasPrefix(next, "-")
}

// applyFlag records what one option means for tc.
func applyFlag(out *ParsedArgs, f flagWord, spec optSpec) {
	switch {
	case spec.role == rolePassUnlessFalse && f.val != "false":
		out.bypass("--" + f.name + " is not cached")
	case strings.HasSuffix(f.name, "isolate") && f.val == "false":
		out.bypass("isolation is off")
	}
	switch f.name {
	case "config":
		out.ConfigPath = f.val
		return
	case "root":
		out.RootDir = f.val
		return
	case "run":
		out.SawRun = f.val == "true"
		if f.val != "true" {
			out.bypass("--run=false watches")
		}
		return
	case "shard":
		shard, ok := parseShard(f.val)
		if !ok {
			// Vitest reports the malformed value itself.
			out.bypass("malformed --shard")
		}
		out.Shard = shard
		return
	case "changed":
		applyChanged(out, f)
		return
	case "watch":
		out.WatchOff = f.val == "false"
		if !out.WatchOff {
			out.bypass("watch mode")
		}
	case "mode":
		out.Mode = f.val
	case "reporter":
		out.HasReporter = true
		out.FullReport = out.FullReport || !reportersOnConsole[f.val]
	case "outputFile":
		out.FullReport = true
	case "maxWorkers":
		out.HasMaxWorkers = true
	}
	appendFlagLists(out, f, spec)
}

// applyChanged reads `--changed [since]`. The flag is neither forwarded nor part of a cache
// key: tc hands Vitest the changed files instead (see changedFiles).
func applyChanged(out *ParsedArgs, f flagWord) {
	switch {
	case f.val == "true", f.val == "false", f.val == "yes", f.val == "no",
		f.val == "" && strings.HasSuffix(f.words[0], "="):
		// Vitest reads these spellings in ways tc does not model: leave them to Vitest.
		out.bypass("--changed=" + f.val)
	}
	out.Changed = true
	out.ChangedSince = f.val
}

func appendFlagLists(out *ParsedArgs, f flagWord, spec optSpec) {
	out.ForwardFlags = append(out.ForwardFlags, f.words...)
	if spec.discovery {
		out.DiscoveryFlags = append(out.DiscoveryFlags, f.words...)
	}
	// reporter and outputFile shape the report, never a result.
	if spec.role == roleNoKey || f.name == "reporter" || f.name == "outputFile" || f.name == "watch" {
		return
	}
	if len(f.words) > 1 {
		out.CacheableFlags = append(out.CacheableFlags, f.words[0]+"="+f.words[1])
		return
	}
	out.CacheableFlags = append(out.CacheableFlags, f.words[0])
}
