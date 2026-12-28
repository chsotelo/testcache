package vitest

import (
	"encoding/json"
	"slices"
	"sync"
)

// moduleFacts lists inputs V8 coverage cannot show. wrapper.config.mjs extracts the first ones
// from each module's source in the Vite main process: modules imported only for their side
// effects, the modules a vi.mock names, the __mocks__ paths whose presence decides how a
// factory-less one resolves and the targets of `export * from`. main-hooks.cjs adds what loading and transforming the module
// read.
type moduleFacts struct {
	BareImports    []string `json:"bareImports"`
	MockCandidates []string `json:"mockCandidates"`
	// MockTargets are the modules a vi.mock names: only their existence matters.
	MockTargets []string `json:"mockTargets"`
	StarTargets []string `json:"starTargets"`
	// ExternalStar is set for a module that re-exports everything of an installed package.
	ExternalStar bool     `json:"externalStar"`
	Reads        []string `json:"reads"`
	Lists        []string `json:"lists"`
	Uncacheable  string   `json:"uncacheable"`
}

type moduleFactsIndex struct {
	mu       sync.RWMutex
	byModule map[string]moduleFacts
}

func indexModuleFacts(rawJSON json.RawMessage) *moduleFactsIndex {
	if len(rawJSON) == 0 {
		return nil
	}
	var raw map[string]moduleFacts
	if err := json.Unmarshal(rawJSON, &raw); err != nil || len(raw) == 0 {
		return nil
	}
	return &moduleFactsIndex{byModule: raw}
}

// loadedFacts is what the modules a test loaded imply together.
type loadedFacts struct {
	// modules are bare-import targets and __mocks__ candidates.
	modules []string
	// sideEffects are the bare-import targets alone: their globs count like an executed
	// module's.
	sideEffects []string
	mocked      []string
	reads       []string
	lists       []string
	uncacheable string
}

// collect returns what the modules a test loaded declare. Bare-import targets are loaded
// modules themselves, so chains are covered.
func (idx *moduleFactsIndex) collect(loadedModules []string) loadedFacts {
	var out loadedFacts
	if idx == nil {
		return out
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	for _, mod := range loadedModules {
		facts, ok := idx.byModule[mod]
		if !ok {
			continue
		}
		out.sideEffects = append(out.sideEffects, facts.BareImports...)
		out.modules = append(append(out.modules, facts.BareImports...), facts.MockCandidates...)
		out.mocked = append(out.mocked, facts.MockTargets...)
		out.reads = append(out.reads, facts.Reads...)
		out.lists = append(out.lists, facts.Lists...)
		if out.uncacheable == "" {
			out.uncacheable = facts.Uncacheable
		}
	}
	return out
}

// starBarrels returns the loaded modules that stand for another one a test depends on: they
// re-export everything of it, directly or through other such barrels. Vitest defines those
// bindings itself, so no function of the barrel runs when one is read.
func (idx *moduleFactsIndex) starBarrels(loaded, executed []string) []string {
	if idx == nil {
		return nil
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	counted := make(map[string]bool, len(executed))
	for _, m := range executed {
		counted[m] = true
	}
	var out []string
	for grown := true; grown; {
		grown = false
		for _, m := range loaded {
			facts := idx.byModule[m]
			if counted[m] {
				continue
			}
			if facts.ExternalStar || slices.ContainsFunc(facts.StarTargets, func(t string) bool { return counted[t] }) {
				counted[m], grown = true, true
				out = append(out, m)
			}
		}
	}
	return out
}
