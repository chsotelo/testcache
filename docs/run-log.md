# Run log

Every `tc vitest` and `tc verify` invocation appends exactly one JSON line to `~/.cache/testcache/runs.jsonl` (under `TESTCACHE_DIR` when set). A line is written with a single `O_APPEND` write under a kernel `flock`, so concurrent `tc` processes never interleave. When the file is over 10 MiB it is rotated to `runs.jsonl.1` and then `runs.jsonl.2`: three files at most. `runs.jsonl`, its rotations, `runs.lock`, `alert-error.log` and `preload-errors.log` are mode 0600 and the cache root 0700; files left by an older version are tightened.

```json
{"schema_version":3,"run_id":"9f86d081884c7d65","time":"2026-11-20T15:04:05.120Z","end_time":"2026-11-20T15:04:07.013Z","tc_version":"v0.3.0","command":"vitest","mode":"cache","invoked_by":"script-shell",
 "repo_root":"/work/app","repo_id":"6c0fb44cf78b0a64eefe00726e860218","cwd":"/work/app","argv":["tc","vitest","run"],
 "files":{"discovered":42,"cached":40,"run":2,"uncacheable":0,"quarantined":0},
 "phases_ms":{"discover":2,"hashing":9,"lookup":3,"lock_wait":0,"run":1840,"persist":31,"gc":0},
 "duration_ms":1893,"vitest_exit":0,"tc_exit":0,"saved_s":63.2,"anomalies":[],
 "env":{"os":"linux","arch":"amd64","ci":false,"node":"v22.11.0","vitest":"3.2.4","package_manager":"pnpm/9.12.0","config_file":"vitest.config.ts"},
 "events":[{"time":"2026-11-20T15:04:05.890Z","level":"info","component":"persist","code":"uncacheable_pass",
   "msg":"a passing file was not cached","attrs":{"file":"tests/api.test.ts","reason":"spawned a process: node"},"count":1}]}
```

| Field | Meaning |
| --- | --- |
| `schema_version` | Layout of the line. Lines without it were written before it existed and follow version 1, which lacks `run_id` and `end_time` and has `time` to the second. Version 2 lacks `env` and `events`. |
| `run_id` | Random 16-hex-digit id of the run; the line an `alertCommand` receives carries it too. |
| `time`, `end_time` | Start and end of the run, UTC, RFC 3339 with milliseconds. Lines are appended when a run ends, so sort by `time` to read them in start order. |
| `tc_version`, `command`, `argv`, `cwd` | The binary, `vitest` or `verify`, and how it was called. Values in `argv` that look like secrets are masked as `***`: `NAME=value` words, the value of options named like token, secret, password, credential, auth, cookie or api/access/private key, `--env.*` values and the user part of URLs. Masking is by name: a secret passed as a bare word is not recognised. A line is at most 32 KiB: long text, attributes and then events are cut to fit (`events_dropped` counts them too). |
| `mode` | `cache` (normal run), `verify`, `passthrough` (watch, UI, `--coverage`, no test files: handed to Vitest), `disabled` (`TC_DISABLE`), `fallback` (plain Vitest after a `tc` panic). |
| `invoked_by` | `direct`, `script-shell`, `node-preload` or `claude-hook`, read from `TC_INVOKED_BY`, which the [integrations](install.md#integrations) set. |
| `repo_root`, `repo_id` | The repository and its cache directory name. |
| `files` | `discovered`: test files selected. `cached`: replayed. `run`: executed. `uncacheable`: passed but not stored (see [When a pass is not cached](how-it-works.md#when-a-pass-is-not-cached)). `quarantined`: executed because they are quarantined. |
| `phases_ms` | Milliseconds per phase. `lock_wait` is the time queued behind another `tc`. |
| `duration_ms`, `saved_s` | Total wall time, and a conservative estimate of the time saved: the worker time of the replayed files divided by the parallelism of the run, plus one Vitest startup only when Vitest did not start. Entries stored by older versions count their share of the run that stored them. |
| `vitest_exit`, `tc_exit` | Exit codes; `vitest_exit` is `null` when Vitest did not run. |
| `anomalies` | List of `{"code","detail"}`, empty for a normal run. |
| `error` | Present only when `tc` itself failed. |
| `env` | Where the run happened: `os`, `arch`, `ci` (the `CI` variable is set), and once the project is inspected `node`, `vitest`, `package_manager` (from `npm_config_user_agent`, else the lockfile) and `config_file` (relative to the repository). Compare them across runs to see what a repository that fails has in common. |
| `events` | The structured log of the run, oldest first; see [Events](#events). Always a list. |
| `events_dropped` | Present when events were not kept (more than 64 distinct ones, or a line over 32 KiB): how many. |

## Anomaly codes

| Code | Raised when |
| --- | --- |
| `slow_run` | The run took more than `max(3 × median, 120 s)`, the median being that of the last 20 successful runs of the same repository and mode that executed a similar number of files (within a factor of two, ± 2 files). Needs at least 5 such runs, read from the last 512 KiB of the log, rotated files included. |
| `slow_hit_path` | A run executed 0 files and still took more than 5 s, lock waits excluded. |
| `long_lock_wait` | The run queued more than 60 s behind another `tc`. |
| `stale_entry` | Revalidation or `tc verify` found a cached pass that fails with identical inputs (the file is then quarantined). |
| `quarantined` | The run executed files that were already quarantined; they keep running uncached until `tc quarantine --clear <file>`. |
| `interrupted` | The run was stopped by `SIGINT` or `SIGTERM`. |
| `internal_error` | `tc` itself failed: a recovered panic, an unexpected I/O error, a corrupt cache file. Errors caused by how `tc` was called (no Vitest in the project, a missing target file) set `error` without this code. |
| `discovery_failed` | Vitest could not list the test files (`detail` holds its error, without Node's warnings): usually a config that does not load or a missing dependency. `tc` ran plain Vitest instead (`mode` `passthrough`), so the run still happened and showed the error in Vitest's words. |
| `node_version_mismatch` | Vitest ran on another Node than the one in the cache keys; nothing was cached. |

## Events

Everything `tc` reports during a run goes through one logger, which writes the same event to stderr and to the `events` of the run's line. Each event has the same fields:

| Field | Meaning |
| --- | --- |
| `time` | When it happened (first occurrence), UTC with milliseconds. |
| `level` | `info`, `notice`, `warn` or `error` (see below). |
| `component` | The part of `tc` it comes from: `cli`, `setup`, `discover`, `hash`, `lookup`, `lock`, `run`, `persist`, `quarantine`, `cache`, `gc`, `runlog`, or `js.config` / `js.worker` / `js.reporter` for the scripts `tc` loads into Vitest. |
| `code` | Stable snake_case name, meant for queries. |
| `msg` | What happened, in words. |
| `attrs` | Details as strings: `error` holds the error, `file` the test file, `path` a cache file, and so on. |
| `count` | How many times it happened. Repeats of the same level, component, code and message are merged into the first, which keeps its `attrs`: every Vitest worker that hits the same failure adds to one event. |

| Level | Stored | Printed on stderr |
| --- | --- | --- |
| `debug` | no | only with `TC_VERBOSE=1` (phase timings, normalization fallbacks) |
| `info` | yes | only with `TC_VERBOSE=1` |
| `notice` | yes | always, as `tc: <msg>` |
| `warn` | yes | always, as `tc: warning: <msg>: <error>` |
| `error` | yes | always, as `tc: error: <msg>: <error>` |

A failure `tc` already shows another way (the error that ends the run, files Vitest gave no result for) is stored without being printed twice. Messages and attribute values are cut at 2000 bytes.

| Code | Level | Meaning |
| --- | --- | --- |
| `phase_timing` | debug | How long a phase of the run took. |
| `normalize_fallback` | debug | A file was hashed byte for byte because it could not be normalized safely. |
| `config_warning` | warn | A config file has a key `tc` does not know. |
| `passthrough` | info | The run went to plain Vitest: a mode `tc` does not cache, or no test files. |
| `changed_unavailable` | info | `--changed` could not list the changed files; plain Vitest ran. |
| `discovery_failed` | warn | `vitest list` failed; plain Vitest ran. `attrs.error` holds Vitest's error. |
| `queued` | notice | The run waited for another `tc` (a test file's key or the checkout's Vitest slot). |
| `uncacheable_pass` | info | A file passed and was not stored. One event per reason (`attrs.reason`, also in the message), counting the files, with the first as `attrs.file`. |
| `static_graph_fallback` | warn | A worker left no V8 coverage for a file; its key uses the static import graph (`attrs.file`). |
| `missing_results` | warn | Vitest reported nothing for some files (a crashed worker); `attrs.count`, `attrs.example`. |
| `stale_entry` | notice | A cached pass failed with identical inputs and was quarantined. |
| `stale_inconclusive` | notice | A cached pass failed while its inputs were changing, or they could not be compared; it was dropped, not quarantined. |
| `quarantine_failed` | warn | That quarantine could not be written. |
| `persist_failed` | warn | The results of the run could not be stored. |
| `cache_write_failed` | warn | A bookkeeping file could not be written (statistics, file hashes, test list, explain record, gc stamp), a lock could not be taken or the cache is not writable; `attrs.error` says why. The next run does more work. |
| `cache_corrupt` | warn | An unreadable cache file was removed. |
| `node_version_mismatch` | warn | Vitest ran on another Node than the cache keys assume; nothing was cached. |
| `gc_done`, `idle_repos_removed` | info | What the daily collection removed. |
| `idle_repo_remove_failed` | warn | The cache of an unused repository could not be removed. |
| `lock_release_failed` | debug | A lock (key, slot, gc or quarantine) could not be released; closing its file frees it anyway. |
| `temp_cleanup_failed` | debug | The temporary directory of a run could not be removed; `tc gc` removes it later. |
| `panic` | error | `tc` panicked; plain Vitest ran or its result was kept, except in `tc verify`, which fails. |
| `fallback_plain_vitest` | info | Plain Vitest replaced the cached run after a panic. |
| `run_failed` | error | `tc` ended with an error (also in `error`). |
| `alert_failed` | warn | The `alertCommand` of an earlier run failed. |
| `js_events_unreadable` | warn | The events file of the Vitest scripts could not be read, or held malformed lines. |
| `hook_install_failed` | warn | `js.worker`: a runtime hook could not be installed (`attrs.hook`, `attrs.node`); that worker's passes are not cached. |
| `coverage_unavailable` | warn | `js.worker`: V8 coverage could not start or be read; the files are keyed on their static imports. |
| `track_json_skipped` | warn | `js.config`: a `trackJson` file is tracked as a whole file (another plugin changes it, or it is not JSON). |
| `vite_unresolved` | info | `js.config`: Vite could not be resolved from the project and was imported by name. |
| `runner_unobserved` | info | `js.worker`: on Vitest 3 when cleanups may run out of order, the end of a test file could not be observed; every module it loads counts as executed. |
| `loader_hooks_unavailable` | info | `js.config`: the config's `vite` import could not be redirected; every `loadEnv` read is recorded. |

Script events are read after `tc vitest` and `tc verify` alike. The scripts write their events to `events.jsonl` in the run's temporary directory (`TESTCACHE_EVENTS_FILE`), and `tc` reads at most 4 MiB of it when Vitest exits, before anything else, so a run that crashed still says why. A component from a script is always under `js.`.

To find what goes wrong in repositories you have not used `tc` in before:

```sh
jq -c 'select(.events[]? | .level == "warn" or .level == "error")
       | {run_id, repo_root, env, events: [.events[] | select(.level == "warn" or .level == "error") | {component, code, msg, attrs, count}]}' \
   ~/.cache/testcache/runs.jsonl
jq -r '.events[]? | "\(.level) \(.component) \(.code)"' ~/.cache/testcache/runs.jsonl | sort | uniq -c | sort -rn
```

## tc log

```text
$ tc log --repo . -n 3
ID        TIME (UTC)                REPO  VIA           MODE   CACHED/RUN/ALL  DURATION  EXIT  SAVED  ANOMALIES
9f86d081  2026-11-20T15:04:05.120Z  app   script-shell  cache  40/2/42         1.9s      0     63.2s  -
1b4e28ba  2026-11-20T15:09:41.004Z  app   claude-hook   cache  42/0/42         14ms      0     65.0s  -
e3b0c442  2026-11-20T15:20:02.377Z  app   direct        cache  41/1/42         6.3s      1     64.1s  stale_entry
```

`tc log --run e3b0` shows that run in full: command, exit codes, file counts, phases, `env`, anomalies and every event. `tc log --anomalies --json | jq .` gives the full records.

## tc report

`tc report [--since <7d|24h|2026-01-31>] [--repo <path>] [--json | --markdown]` summarizes the whole log, rotated files included.

- `--since` takes days, hours or a UTC date. `--repo` keeps one repository.
- It prints a text report by default. `--markdown` suits `$GITHUB_STEP_SUMMARY`. `--json` prints the summary with its own `schema_version`.
- **Time**: gross saved (the sum of `saved_s`), minus queue wait, minus tc's own work (discover, hashing, lookup, persist, gc), gives net saved. A negative net means tc cost more than it saved. The cost of recording coverage while tests run is not measured, so it is not subtracted. Saved time is an estimate.
- **Cache**: file hit rate and the runs served wholly from the cache.
- **Why passing files were not cached**: the most frequent reasons, with an example and what you can do.
- Also: runs handed to plain Vitest and why, per-repository totals, and anomalies.

## Alerts (`alertCommand`)

When a run ends with any anomaly other than `interrupted` and `alertCommand` is configured in the user config, `tc` runs it through `/bin/sh -c` with the JSON line on stdin (the helper process receives it on its stdin too, never on its command line). `tc` has no network code: the command decides where the alert goes.

```json
{ "alertCommand": "curl -fsS -m 8 -d @- https://ntfy.example/tc-alerts" }
```

The command runs in a detached helper process, so it can neither delay nor fail the test run. It is killed after 10 s. If it fails or times out, the next `tc` run prints the reason once on stderr (`tc: warning: the alertCommand of an earlier run failed: ...`) and records it as an `alert_failed` event.
