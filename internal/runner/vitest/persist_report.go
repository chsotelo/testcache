package vitest

import (
	"encoding/json"
)

// What tc-reporter.mjs and the worker hooks write about a run.

type coverageFile struct {
	TestPath      string   `json:"testPath"`
	HasCoverage   *bool    `json:"hasCoverage,omitempty"`
	ExecutedFiles []string `json:"executedFiles"`
	LoadedFiles   []string `json:"loadedFiles,omitempty"`
	FsReads       []string `json:"fsReads,omitempty"`
	FsExists      []string `json:"fsExists,omitempty"`
	FsModes       []string `json:"fsModes,omitempty"`
	FsLists       []string `json:"fsLists,omitempty"`
	FsTrees       []string `json:"fsTrees,omitempty"`
	FsLinks       []string `json:"fsLinks,omitempty"`
	// FsPresent are the paths among the ones above that were there before the run.
	FsPresent         []string `json:"fsPresent,omitempty"`
	EnvReads          []string `json:"envReads,omitempty"`
	UncacheableReason string   `json:"uncacheableReason,omitempty"`
	// JSONReads maps a tracked JSON file to the reads made of it (see fingerprint.JoinJSONReads),
	// or to jsonReadWhole when the worker could not or would not tell them apart.
	JSONReads map[string][]string `json:"jsonReads,omitempty"`
}

type reportPayload struct {
	Modules     []reportModule    `json:"modules"`
	Projects    []reportedProject `json:"projects,omitempty"`
	ImportGlobs json.RawMessage   `json:"importGlobs,omitempty"`
	MainInputs  *reportMainInputs `json:"mainInputs,omitempty"`
	// ModuleFacts maps a module to what its source statically implies (see module_facts.go).
	ModuleFacts       json.RawMessage `json:"moduleFacts,omitempty"`
	UncacheableReason string          `json:"uncacheableReason,omitempty"`
	NodeVersion       string          `json:"nodeVersion,omitempty"`
	// Present are the paths the main process read that were there before the run.
	Present []string `json:"present,omitempty"`
	// Typecheck is how Vitest ran tsc, for each project whose type tests ran.
	Typecheck []reportTypecheck `json:"typecheck,omitempty"`
	// UnhandledErrors counts the errors Vitest reported outside any test, which fail the run
	// while every file passes; FirstUnhandledError describes the first.
	UnhandledErrors     int    `json:"unhandledErrors,omitempty"`
	FirstUnhandledError string `json:"firstUnhandledError,omitempty"`
}

// reportMainInputs is what tc-reporter.mjs saw the Vite main process read (absolute paths).
type reportMainInputs struct {
	Files      []string            `json:"files"`
	Root       string              `json:"root"`
	EnvDir     string              `json:"envDir"`
	EnvKeys    []string            `json:"envKeys"`
	PerProject map[string][]string `json:"perProject,omitempty"`
	// ForceRerunTriggers is null when the reporter could not read them.
	ForceRerunTriggers []string `json:"forceRerunTriggers"`
}

type reportModule struct {
	TestPath    string `json:"testPath"`
	ProjectName string `json:"projectName,omitempty"`
	RelativeID  string `json:"relativeId"`
	Passed      bool   `json:"passed"`
	State       string `json:"state"`
	DurationMs  int64  `json:"durationMs"`
	// WorkerMs is DurationMs plus what the worker spent before the tests: environment,
	// harness, imports and setup files.
	WorkerMs int64 `json:"workerMs"`
	// Workers is maxWorkers as the run's config resolved it, 0 when it sets none.
	Workers       int      `json:"workers,omitempty"`
	TestsTotal    int      `json:"testsTotal"`
	TestsPassed   int      `json:"testsPassed"`
	TestsFailed   int      `json:"testsFailed"`
	TestsSkipped  int      `json:"testsSkipped"`
	FailedTests   []string `json:"failedTests,omitempty"`
	Logs          []string `json:"logs"`
	StaticImports []string `json:"staticImports"`
	// UncacheableReason is set for a module the reporter knows tc cannot follow.
	UncacheableReason string `json:"uncacheableReason,omitempty"`
	// Typecheck marks a type test: tsc checked it, nothing ran it.
	Typecheck bool `json:"typecheck,omitempty"`
}
