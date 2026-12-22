package vitest

import "strings"

// This file is the one list of the Vitest options tc models, read from the cliOptionsConfig of
// Vitest 3.2, 4.1 and 5.1. An option that is not here, or is spelled in a way tc does not
// model, sends the run to plain Vitest unchanged.

type optKind uint8

const (
	// optBool takes no value: like cac, only a following "true" or "false" belongs to it.
	optBool optKind = iota
	// optValue requires a value, "--x=v" or "--x v".
	optValue
	// optOptional takes the next word as its value unless that word is a flag.
	optOptional
)

type optRole uint8

const (
	// roleKey, the zero value, joins the cache key.
	_ optRole = iota
	// roleNoKey changes what is printed or how many run at once, never a file's result.
	roleNoKey
	// rolePassUnlessFalse is cached only when switched off.
	rolePassUnlessFalse
	// roleSpecial is read by ParseArgs itself.
	roleSpecial
)

type majorSet uint8

const (
	majorV3 majorSet = 1 << iota
	majorV4
	majorV5

	majorsAll = majorV3 | majorV4 | majorV5
	majorsV45 = majorV4 | majorV5
)

type optSpec struct {
	kind   optKind
	role   optRole
	majors majorSet
	// repeats allows the option more than once; Vitest refuses a repeated scalar option.
	repeats bool
	// discovery marks the options that change which files Vitest selects.
	discovery bool
}

// majorBit is the set holding one Vitest major. A major tc does not know behaves like the
// nearest one it does.
func majorBit(version string) majorSet {
	switch major := vitestMajor(version); {
	case major > 0 && major <= 3:
		return majorV3
	case major == 4:
		return majorV4
	default:
		return majorV5
	}
}

// shortOptions maps the one-letter aliases tc models.
var shortOptions = map[string]string{"r": "root", "c": "config", "t": "testNamePattern", "w": "watch", "p": "project"}

var vitestOptions = buildOptionTable()

func buildOptionTable() map[string]optSpec {
	table := map[string]optSpec{}
	add := func(spec optSpec, names string) {
		for _, name := range strings.Fields(names) {
			table[name] = spec
		}
	}
	all := majorsAll

	add(optSpec{kind: optValue, role: roleSpecial, majors: all}, "root config shard outputFile")
	add(optSpec{kind: optBool, role: roleSpecial, majors: all}, "run watch isolate")
	add(optSpec{kind: optOptional, role: roleSpecial, majors: all}, "changed")
	add(optSpec{kind: optValue, role: roleSpecial, majors: all, repeats: true}, "reporter")

	add(optSpec{kind: optValue, majors: all, discovery: true}, "mode dir configLoader")
	add(optSpec{kind: optValue, majors: all, discovery: true, repeats: true}, "exclude")
	add(optSpec{kind: optValue, majors: all, role: roleNoKey, discovery: true, repeats: true}, "project")
	add(optSpec{kind: optValue, majors: majorsV45, discovery: true, repeats: true}, "tagsFilter")
	add(optSpec{kind: optBool, majors: majorsV45, discovery: true}, "strictTags")

	add(optSpec{kind: optValue, majors: all}, "testNamePattern pool environment testTimeout hookTimeout "+
		"teardownTimeout slowTestThreshold maxConcurrency attachmentsDir retry "+
		"sequence.seed sequence.hooks sequence.setupFiles")
	add(optSpec{kind: optOptional, majors: all}, "bail")
	add(optSpec{kind: optBool, majors: all}, "globals dom fileParallelism logHeapUsage allowOnly "+
		"dangerouslyIgnoreUnhandledErrors sequence.shuffle sequence.shuffle.files sequence.shuffle.tests "+
		"sequence.concurrent expandSnapshotDiff disableConsoleIntercept printConsoleTrace "+
		"includeTaskLocation cache expect.requireAssertions")
	add(optSpec{kind: optValue, majors: all}, "expect.poll.interval expect.poll.timeout")

	add(optSpec{kind: optValue, majors: all, role: roleNoKey}, "maxWorkers")
	add(optSpec{kind: optOptional, majors: all, role: roleNoKey}, "silent")
	add(optSpec{kind: optBool, majors: all, role: roleNoKey}, "hideSkippedTests passWithNoTests color clearScreen")

	add(optSpec{kind: optBool, majors: all, role: rolePassUnlessFalse}, "coverage coverage.enabled ui open")
	add(optSpec{kind: optBool, majors: majorsV45, role: rolePassUnlessFalse},
		"detectAsyncLeaks experimental.fsModuleCache")
	add(optSpec{kind: optBool, majors: majorV5, role: rolePassUnlessFalse}, "fsModuleCache lastFailed sinceLastRun")

	add(optSpec{kind: optValue, majors: majorsV45, repeats: true}, "execArgv")
	add(optSpec{kind: optValue, majors: majorsV45}, "vmMemoryLimit retry.count retry.delay retry.condition")
	add(optSpec{kind: optValue, majors: majorV5}, "repeats fsModuleCachePath")
	add(optSpec{kind: optBool, majors: majorV5}, "injectCjsGlobals")

	add(optSpec{kind: optValue, majors: majorV3}, "minWorkers")
	for _, pool := range []string{"threads", "vmThreads", "forks", "vmForks"} {
		prefix := "poolOptions." + pool + "."
		values := []string{"maxThreads", "minThreads", "memoryLimit", "maxForks", "minForks"}
		for _, name := range values {
			add(optSpec{kind: optValue, majors: majorV3}, prefix+name)
		}
		add(optSpec{kind: optBool, majors: majorV3}, prefix+"useAtomics "+prefix+"singleThread "+prefix+"singleFork")
		add(optSpec{kind: optBool, majors: majorV3, role: roleSpecial}, prefix+"isolate")
	}
	return table
}

// camelCaseOption is cac's camelcaseOptionName: "a-b" becomes "aB" in the first dot segment
// only.
func camelCaseOption(name string) string {
	head, rest, dotted := strings.Cut(name, ".")
	b := []byte(head)
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); i++ {
		if b[i] == '-' && i > 0 && i+1 < len(b) && isLower(b[i-1]) && isLower(b[i+1]) {
			out = append(out, b[i+1]-'a'+'A')
			i++
			continue
		}
		out = append(out, b[i])
	}
	if dotted {
		return string(out) + "." + rest
	}
	return string(out)
}

func isLower(c byte) bool { return c >= 'a' && c <= 'z' }

// reportersOnConsole print what happened and write no file or machine-readable stream, so a
// run that replays cached files still tells the truth with them.
var reportersOnConsole = map[string]bool{
	"default": true, "basic": true, "verbose": true, "dot": true, "tree": true,
	"minimal": true, "agent": true, "hanging-process": true, "github-actions": true,
}
