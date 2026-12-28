# Configuration

`tc` loads and merges JSON config files in order (later files override scalar settings and append to `exclude`/`env`):

1. `~/.config/testcache/config.json` and `~/.config/testcache/testcache.json` (or `$TESTCACHE_CONFIG_DIR`)
2. `<repo-root>/testcache.json`
3. `<project-root>/testcache.json` (when running in a monorepo subdirectory)

| Key | Type | Default | Description |

| --- | --- | --- | --- |
| `exclude` | `string[]` | `[]` | Glob patterns (`*`, `?`, `[...]`, `{a,b}`, `**`) relative to the project root for test files that always run uncached. A malformed pattern is an error. |
| `env` | `string[]` | `[]` | Additional environment variable names included in `baseKey`. |
| `maxConcurrentRuns` | `int` | `1` | Maximum concurrent Vitest invocations per checkout (each `git worktree` counts on its own). When no config file sets it, a run of at most 5 files that does not type-check may use one extra slot, so it does not wait behind a full suite. |
| `maxWorkers` | `int` | unset | Cap passed to Vitest as `--maxWorkers` unless the flag is given on the CLI. Unset, the number of workers is left to Vitest and to the project's own config, so a run that misses the cache is not slower than plain Vitest. Set it to share a machine between several runs. Not part of the cache key. |
| `maxCacheBytes` | `int64` | `1073741824` (1 GiB) | Per-repository cache size limit before LRU eviction. |
| `maxAgeDays` | `int` | `30` | Maximum age in days before unused cache files expire. A repository's value applies to its own cache only; the caches of other, unused repositories are removed by the user config's value. |
| `normalizeHash` | `bool` | `true` | Strip non-meaningful comments, normalize multi-line whitespace and drop top-level type-only TypeScript statements when hashing executed JS/TS/JSX/CSS modules and test files (files a test reads are always hashed byte for byte); set `false` for raw byte hashing. |
| `revalidateRate` | `float64` | `0.02` | Probability (`0.0`–`1.0`) that each cache hit is re-run on `tc vitest` to detect flaky tests or untracked inputs. |
| `alertCommand` | `string` | `""` | Shell command run with the run-log line on stdin when a run has anomalies (see [Alerts](run-log.md#alerts-alertcommand)). Only the user config may set it; in a repository file it is ignored with a warning. |
| `trackJson` | `string[]` | `[]` | JSON files a test depends on key by key instead of as a whole (see [Large JSON files](#large-json-files-trackjson)). Paths are relative to the config file that lists them; `*` matches inside one directory, and `{a,b}` works too. In a repository file, matches whose real path is outside the repository are ignored with a warning. |
| `partialReports` | `bool` | `false` | Keep caching runs whose report a machine reads; the report then lists only the files that ran (see [Reports](commands.md#reports)). |

Unknown keys are ignored with a warning that names the closest known key (keys starting with `$` are not reported). A UTF-8 byte order mark is accepted. `maxAgeDays` is capped at 100000, and sizes saturate instead of overflowing.

Only `exclude`, `env`, `normalizeHash` and `trackJson` are part of the cache keys. Changing any other setting does not invalidate existing entries.

Example `testcache.json`:

```json
{
  "exclude": ["**/*.integration.test.ts", "tests/e2e/**"],
  "env": ["API_BASE_URL", "FEATURE_FLAGS"],
  "maxConcurrentRuns": 1,
  "maxWorkers": 4,
  "maxCacheBytes": 1073741824,
  "maxAgeDays": 30,
  "normalizeHash": true,
  "revalidateRate": 0.02
}
```

## Large JSON files (`trackJson`)

A translations file that every test loads invalidates the whole suite each time a text is added. List it, and a test depends only on the keys it read:

```json
{ "trackJson": ["src/locales/*.json"] }
```

- **What counts as a read**: the value of a key, a key that was looked up and is missing, and the list of keys when the object is enumerated. A test that enumerates the file (`Object.keys`, a spread, `JSON.stringify`) depends on everything it enumerated, and one that makes more than 1,000 different reads depends on the whole file.
- **A copy made while the tests start defeats it.** If the app or a setup file spreads or clones the dictionary (`const { formats, ...rest } = messages`), every test reads all of it and nothing is saved. Results stay correct.
- **Named exports**: Vite exports each top-level key that is a valid identifier, and reads those values when the file loads. They count for every test that imports the file; keys such as `menu.title` and nested keys do not.
- **It is opt-in because the tests receive a `Proxy`** instead of the plain object. `structuredClone` and `postMessage` reject a proxy, so a test that clones the dictionary that way fails with it on.
- A JSON file with half of a surrogate pair escaped (`"\ud800"`) or bytes that are not UTF-8 is tracked as a whole file.
- Only the module Vite makes from the file is followed. If a plugin compiles the JSON into something else, or it is imported with a query such as `?raw` or read through `fs`, the test depends on the whole file.

## Environment variables

| Variable | Effect |
| --- | --- |
| `TC_DISABLE` | Any value except empty and `0` turns tc off. See [install](install.md#turning-everything-off-tc_disable). |
| `TC_VERBOSE` | `1` prints every event of a run to stderr. |
| `TESTCACHE_DIR` | Cache root (default `~/.cache/testcache`). |
| `TESTCACHE_CONFIG_DIR` | User config directory (default `~/.config/testcache`). |
| `TESTCACHE_REPO_ID` | Names the repository, so checkouts at different paths share one cache. |

## Cache location and bounds

- **Cache root**: `~/.cache/testcache/` (overridable via `TESTCACHE_DIR`). A relative `TESTCACHE_DIR` or `TESTCACHE_CONFIG_DIR` is made absolute against the directory `tc` was started in.
- **Repository identity**: the git directory shared by a checkout and its worktrees, or the checkout path outside git. It is read from `.git` and `commondir` and confirmed by git's back reference (`worktrees/<n>/gitdir`, or a submodule's `core.worktree`). A `.git` file that git does not confirm gets the checkout path as identity. `TESTCACHE_REPO_ID` replaces it with a name of your choice, so clones at different paths share one cache (keys use repo-relative paths and content, so this is safe).
- **Per-repo directory**: `~/.cache/testcache/<repo-id>/`, where `<repo-id>` is the first 16 bytes (32 hex chars) of SHA-256 of the repository identity. See [worktrees](how-it-works.md#worktrees-share-one-cache).
- **Layout**:
  - `entries/`, `deps/`, `discovery/`, `meta/`: cached outputs, dependency lists, discovery snapshots, `explain` metadata, and the main-process input records (`meta/config-*.json`).
  - `filehashes.json`, `stats.json`, `quarantined.json`, `gc.stamp`: per-repo file hash cache, cumulative stats, quarantined test list (a `quarantine.json` of an earlier version is still read and merged), and last-GC timestamp.
  - `locks/`, `runtime/`: `flock` lock files (`locks/active.lock` is held by runs and keeps `tc clean` away), materialized runner scripts, and ephemeral `run-*` directories.
  - `<cache-root>/env.key` and `format-version`: the key of the environment value hashes, and the format the cache root was last swept for.
  - `<cache-root>/node-versions.json`: shared `node --version` lookup cache (binary identity, plus version pins for shims).
  - `<cache-root>/preload-errors.log` (+ `.1`): runs the [Node preload](install.md#node-preload) could not hand to `tc`.
  - `<cache-root>/runs.jsonl` (+ `.1`, `.2`), `runs.lock`, `alert-error.log`: the [run log](run-log.md), its append lock and the last `alertCommand` failure. `tc clean --all` removes them with everything else.
- **Bounds & eviction**: bounded per repository by `maxCacheBytes` (default `1 GiB`) and `maxAgeDays` (default `30` days). Cache hits update entry/dep mtimes in place (throttled to 1 minute) for accurate LRU eviction. `tc` runs non-blocking opportunistic GC at most once every 24 hours after an actual test run; `tc gc` runs blocking GC immediately and removes orphaned temp/run files and unused key and discovery lock files older than 1 hour. Both also delete the cache directory of any other repository unused for the user config's `maxAgeDays` (default 30), so the cache of a deleted or moved checkout does not stay behind forever.
