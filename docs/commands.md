# Commands

Run Vitest through `tc` from a project directory:

```sh
tc vitest [vitest args] [files...]
tc vitest tests/a.test.ts
tc vitest run -t "adds" tests/
tc vitest related --run src/a.ts           # the tests that import src/a.ts, cached too
tc vitest run --changed origin/main        # the tests affected since origin/main, cached too
tc vitest --no-cache tests/a.test.ts       # bypass cache read/write (like Go's -count=1)
tc vitest --no-revalidate tests/a.test.ts  # disable revalidation sampling for one run
TC_VERBOSE=1 tc vitest                     # print every event of the run, with per-phase timings, to stderr
```

## All commands

| Command | Description |
| --- | --- |
| `tc vitest [--no-cache] [--no-revalidate] [vitest args] [files...]` | Run Vitest with per-file caching; exit code matches Vitest (`0` on full hit). |
| `tc explain [vitest args] [files...]` | Inspect cache status (`cached` or `not cached (<reason>)`) in pure Go without starting Node. |
| `tc verify [vitest args] [files...]` | Pre-merge safety net: run selected files (default: all discovered) with no cache, compare against cached entries for the current keys, delete and quarantine stale entries. See [Revalidation and verification](#revalidation-quarantine-and-tc-verify). |
| `tc quarantine [--clear <file>]` | List quarantined test files (with date and failing test names). With Vitest projects each line reads `[project] file`. `--clear <file>` releases the file in every project; `--clear "[project] file"` releases one pair. |
| `tc log [-n <runs>] [--anomalies] [--errors] [--repo <path>] [--json] [--run <id>]` | Show the last runs from the [run log](run-log.md) (default 20) as a table; `--anomalies` keeps the flagged ones, `--errors` keeps the runs where `tc` ended with an error, usage errors included (what `tc doctor` counts), `--repo .` the current repository, `--json` prints the raw lines, `--run <id>` shows the runs whose id starts with `<id>` in full, events included. |
| `tc report [--since <7d\|24h\|2026-01-31>] [--repo <path>] [--json \| --markdown]` | Summarize the run log: time saved, hit rate, why passing files were not cached. See [tc report](run-log.md#tc-report). |
| `tc doctor` | Check the install: binary, `TC_DISABLE`, script shell, Node preload (file and `NODE_OPTIONS`), failures the preload logged, and the last runs by how they reached `tc`. A machine where `tc` is not activated is ok, with how to activate. Exits `1` when a configured script shell (environment or user `.npmrc`) or a configured preload does not exist. Another existing shell is not a failure: it is reported as `tc is not active` for that package manager. |
| `tc stats` | Show repo ID, cache directory, cumulative hits/misses, time saved, entry count, and cache size. |
| `tc gc` | Run blocking garbage collection (`maxAgeDays`, `maxCacheBytes` LRU eviction), clean stale temp/run files and remove the caches of unused repositories. |
| `tc clean [--all]` | Clear the cache of the current repository, or of all repositories under the cache root with `--all`. Only what `tc` created is removed; the root directory is removed only if nothing else is left in it. A repository that a run of any checkout is using is left alone and `tc clean` exits `1`. |
| `tc --version` (`tc version`, `-v`) | Print the `tc` binary version. |
| `tc help` (`--help`, `-h`) | Print CLI usage. |

### Arguments

`tc` parses arguments the way Vitest does: `--kebab-case` equals `--camelCase`, `--x=v` and `--x v` are the same, `--no-x` negates, and the subcommand is the first positional wherever it stands (`vitest --mode test run`).

`tc` models a fixed list of Vitest options. Any other option, a spelling it does not model, a repeated scalar option or an option your Vitest major does not have sends the run to plain Vitest unchanged (not cached). `TC_VERBOSE=1` says which word did it. The modes that are never cached are listed in [Limits](limits.md#never-cached).

**Watch mode.** When plain Vitest would watch (no `run`, `--run` or `--watch=false`, a terminal on stdin, `CI` unset or `false`, and on Vitest 4+ no coding agent), `tc` hands the run to Vitest.

**What Vitest receives.** `tc` gives Vitest the exact files to run, not your path filters, so running `a.test.ts` does not also run `sub/a.test.ts`. Positional filters select files by Vitest's own rule (a substring of the path from the project's `dir`, the filter resolved from the current directory). When the tree holds symlinks, `tc` asks `vitest list` with the filters, once per set of filters. Vitest runs in your directory, with `--root` when the root differs, so `process.cwd()` in a test is what it is without `tc`. The config is looked up as Vitest does: `--config` relative to the root; otherwise `vitest.config.*` then `vite.config.*` in the root and, on Vitest 3 and 4, its parents. Vitest 5 looks only in the root.

### Reports

A report must list every file. So `--outputFile*` and `--reporter` `json`, `junit`, `html`, `blob`, `tap`, `tap-flat` or a custom reporter run plain Vitest, and a config that sets such a reporter stores no pass. The console reporters (`default`, `basic`, `verbose`, `dot`, `tree`, `minimal`, `agent`, `hanging-process`, `github-actions`) stay cached.

`"partialReports": true` in `testcache.json` keeps caching such runs, if you accept a report with only the executed files. `tc`'s own lines then go to stderr, and the Vitest process gets `TESTCACHE_PARTIAL_REPORTS=1`.

### Reading the output

Vitest prints its own summary for the files it executed; `tc` then replays the cached files and closes with totals for the whole selection:

```text
 Test Files  12 passed (12)                      <- Vitest: only what it executed now
      Tests  111 passed (111)
 ✓ src/pages/Users.test.jsx (27 tests) (cached)
 ...
 Test Files  156 passed (156) [tc total: 144 cached + 12 run]
      Tests  2005 passed (2005) [tc total]
tc: 156 files, 144 cached, 12 run, saved 183.2s
tc: "(cached)" = that test file passed before with identical inputs (...) and its result was replayed; nothing was skipped. Real run: add --no-cache (or TC_DISABLE=1). Reason per file: tc explain <file>.
```

The `[tc total]` lines and the last line are there for whoever filters the output with `grep "Test Files"` and has never heard of `tc`, which is usually a coding agent: read alone, Vitest's count looks as if test files had gone missing. They are printed whenever at least one file came from the cache, and left out when the outcome of the executed files is unknown rather than guessed.

### Verbose Diagnostics (`TC_VERBOSE=1`)

Setting `TC_VERBOSE=1` prints every [event](run-log.md#events) of the run to `stderr`, the debug ones included: one line per phase, and after the message of each stored event its component, code and attributes in brackets.

```text
tc: [verbose] discover: 1ms (cache, 5 files)
tc: [verbose] hashing: 1ms (5 files)
tc: [verbose] lookup: 0ms (5 hits, 0 misses)
tc: [verbose] run: 0ms (0 files, skipped)
tc: [verbose] persist: 0ms (0 saved, skipped)
tc: [verbose] gc: 0ms (0 removed, skipped)
```

### Explaining Cache Misses (`tc explain`)

`tc explain [files...]` reports why each file is or is not cached without invoking Node, including:
- `first run` / `previous run failed`
- `dependency changed: <path> (<old>→<new>)`
- `new file: <path> (missing→<new>)` / `missing file: <path> (<old>→missing)`
- `test file changed: <path> (<old>→<new>)`
- `env var changed: <KEY> (its value)`, or `(<unset>→<set>)` when it appeared or disappeared (values are never shown)
- `config/lockfile changed: <path> (<old>→<new>)` / `testcache.json config changed`
- `node version changed` / `vitest version changed` / `vitest flags changed`
- `cache format version changed` / `cache entry missing or evicted` / `dependency record missing or evicted`
- `excluded by vitest config` / `excluded by testcache.json`
- `quarantined: was cached as passing but failed on re-run with identical inputs (likely flaky or depends on an untracked input)`
- why a pass was not stored (see [When a pass is not cached](how-it-works.md#when-a-pass-is-not-cached)), e.g. `modified during the run or less than <margin> before it: <path>`, `changed during the run: <path>`, `removed during the run: <path>`, `spawned a process: <program>` (the program only, never its arguments), `network access: <host:port>`, `tc hooks did not load for this file`, `could not read a file the test depends on: <path>`, `vitest config disables isolation (isolate: false)`, `node version mismatch`

## Revalidation, quarantine and `tc verify`

**Revalidation sampling (`revalidateRate`, default `0.02`).** `tc vitest` re-runs some cache hits to catch flaky or under-tracked tests. Disable it for one run with `--no-revalidate`. Passing re-runs update the cache as usual. The rule depends on whether Vitest starts anyway:

- **Some file has to run.** Each cache hit is re-run with probability `revalidateRate`.
- **Everything is cached.** One decision is made for the whole run, with probability `revalidateRate`. Only if it says yes does Vitest start, and it re-runs that share of the files (rounded up, at least one). So the chance of starting Node does not grow with the size of the suite.

- **Quarantine**: if a re-run of a cached passing entry fails with identical inputs, `tc` deletes the entry, prints a warning, and records the file (per project) in `quarantined.json` with the date and failing test names. This covers revalidations, `tc verify`, and a cached pair that Vitest runs again because the same file missed in another project. Before calling the inputs identical, `tc` recomputes the key after the run and applies the checks it applies before storing a pass; if an input changed meanwhile the failure is **inconclusive**: the entry is dropped and nothing is quarantined. Quarantined files always run uncached until released with `tc quarantine --clear <file>`. The list survives cache format changes. If it cannot be read, no file is taken from the cache in that run; if it cannot be parsed it is renamed to `*.corrupt`, with a warning, and every file runs that time.
- **Pre-merge verification (`tc verify`)**: runs all discovered (or selected) test files uncached, compares each file's result against the cached entry for the same current key, and reports checked files, agreeing cached entries, **stale entries** (cached pass, now fails, same key: deleted and quarantined), new failures without an entry, `not verified` files (Vitest reported nothing about them) and `inconclusive (inputs changed during the run)` files. It exits `0` only when every selected file was compared, nothing is stale or failing and Vitest exited `0`. A panic of `tc` exits `1`: plain Vitest never stands in for a verification.
