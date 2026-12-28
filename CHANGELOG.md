# Changelog

All notable changes to testcache (`tc`) are recorded here.

## v0.6.0 - 2026-12-28

### Changed

- **The installer no longer activates `tc` by itself.** A fresh install puts only the binary and prints how to activate. `--global` activates machine-wide (`curl ... | sh -s -- --global`). An upgrade keeps the existing activation. `--no-integrations` installs the binary and changes no shell file or `.npmrc`; `--no-node-preload` activates only the script shell.
- **`--global` reaches bash login shells.** It writes the block to `~/.zshenv` and, when the login shell is bash, to `~/.bashrc` and the file a bash login shell reads (`~/.profile` is created if none exists). Uninstall removes the block from every shell file.
- **The first run after upgrading runs every file.** The cache format is now `tc/v15`: each Vitest project's own root, `envDir`, `.env` files and config files are part of its key.
- **Revalidation is decided once when everything is cached.** With probability `revalidateRate` the run starts Vitest and re-runs that share of the files, so a fully cached run usually never starts Node, however large the suite. When Vitest starts anyway, each hit is still sampled on its own.
- **A small run does not wait behind a full suite.** Runs of at most 5 files get one extra queue slot, unless they type-check or a config sets `maxConcurrentRuns`.
- **Fewer passes are refused right after an edit.** The 2 s "modified just before the run" margin is 150 ms on local filesystems with nanosecond change times.
- **Saved time is a conservative estimate**: the worker time of the replayed files divided by the parallelism of the run, plus one Vitest startup only when Vitest did not start.
- **`tc doctor` reports a machine where `tc` is not activated as ok,** with how to activate.
- **The README is short;** the reference moved to `docs/`.
- **CI runs the test suite on every supported Vitest major.**

### Fixed

- **False passes found by review.** These now invalidate or are not cached: a `globalSetup` that connects or spawns through any library (or its own socket); one that lists the environment's variable names; what a plugin's start-up hook lists or checks for; `import.meta.glob` in a module shared by projects, with `as const` options, with a group or extglob pattern, or reaching outside the repository; `vi.mock<...>` with a generic that holds parentheses; symlinks retargeted during a run.
- **Switching `--mode` back keeps the hits** of projects with setup files per mode.
- **A file that prints more than 1 MiB is not cached**, and the daily gc prunes the file hash index.
- **False passes.** Changes to a Vitest project's own `.env`, `envDir`, tsconfig and postcss files now invalidate, as do inputs of a project edited during the run and those of a config whose root is elsewhere.
- **A module a test imports but never uses is a dependency** on what runs when it loads: a new top-level side effect or a deleted file invalidates.
- **A module named by `vi.mock` must still exist.** Deleting or renaming it replayed the pass. Its content is still not an input.
- **A custom environment, runner, snapshot environment or parallel setup file inside a Vitest 3 project is observed.** What it read while loading was missed.
- **What a plugin hook of a project reads invalidates.**
- **A pass that could not replace the entry of a failed re-run** can no longer keep that old entry alive.
- **A full, read-only or deleted cache no longer fails passing tests.**
- **`structuredClone` refuses a proxy again.** Under `tc` it cloned any proxy of a plain object, so a test that fails with `DataCloneError` in plain Vitest passed.
- **DNS queries and `Object.getOwnPropertyDescriptors(process.env)` are seen.**
- **Without V8 coverage, Vitest 3 passes are keyed on the static import graph,** which was found empty.
- **`vitest related` honours custom `forceRerunTriggers`,** and `related` or `--changed` with `--shard` run plain Vitest, which shards the related files.
- **A run that starts only some Vitest projects no longer drops what the others' `globalSetup` read,** which made their files miss on every later run.
- **No `applies the same plugin multiple times` warning** on Vitest 5 inline projects.

### Security

- **A repository's `testcache.json` is trusted less.** Only the user config may set `alertCommand`. `trackJson` matches outside the repository are ignored. `maxAgeDays` applies to the repository's own cache only; unused repositories are removed by the user config's value.
- **A crafted `.git` file cannot take another repository's cache.** The identity is confirmed by git's back reference; otherwise it is the checkout path.
- **tc's git calls turn off fsmonitor, hooks and filters** from the repository's config.
- **Installer values are quoted.** A prefix containing `${`, `;`, `#` or a backslash is not written to `.npmrc`, and one with whitespace or a double quote does not get the Node preload.
- **Release artifacts carry a build provenance attestation:** `gh attestation verify <archive> --repo chsotelo/testcache`.

### Added

- **Vitest projects given as paths or globs are cached** (`test.projects: ['packages/*']`, a project's config file, a Vitest 3 workspace file). They ran every file on every run before.
- **`tc report [--since <7d|24h|2026-01-31>] [--repo <path>] [--json | --markdown]`** summarizes the run log: time saved net of tc's own cost, hit rate and why passing files were not cached. In CI: `tc report --markdown >> "$GITHUB_STEP_SUMMARY"`.

## v0.5.0 - 2026-12-22

### Fixed

- **A run that fails on an error outside any test no longer turns green from the cache.** Vitest fails a run on a promise rejected and never handled, an exception thrown after a test ended, or a type error outside the type tests, while every file passes. `tc` stored those passes, so the next run replayed them and exited 0. Nothing of such a run is stored now, and `tc explain` names the error.
- **A project whose test files Vitest cannot list still gets its test run.** When `vitest list` failed (a config that does not load, a missing dependency), `tc` exited with an error, Vitest never ran, and the run was logged as an internal error of `tc`. It now runs plain Vitest, which shows the error in its own words, and logs the anomaly `discovery_failed`.
- **The reason for a `vitest list` failure is the real one.** Only its first line was kept, which was often a Node warning (`The 'NO_COLOR' env is ignored...`). Warnings, stack frames and dividers are now skipped, and up to three lines are kept.
- **A pass could be replayed after a change outside the repository root.** A test that ran code outside the detected root (the nearest directory with a `.git`) was keyed without that code. This typically happens in a monorepo copied without `.git`, where a package's sibling packages are outside its root. Such a test is no longer cached, and `tc explain` names the module and the root. Run `git init` at the top of the copy to have those files tracked.
- **Totals no longer hide a test file whose worker crashed.** When a worker dies (out of memory, a native crash), Vitest leaves its file out of its report. The combined total used to read `N passed (N)`. It now counts the file as `without result` and names it.
- **Custom pools no longer fail every test.** A plugin can move tests to a pool that is not one of Vitest's own, such as an edge or worker runtime, where tc's hooks cannot load. Those files now run exactly as without `tc`, are not cached, and `tc explain` gives the reason. A hook that cannot be installed in a worker now marks the test as uncacheable instead of failing it.
- **A run that fails after locking its files frees the locks.** When Vitest could not be started (a temporary directory that could not be created, a slot that could not be taken), the locks taken for the files to run stayed held until the process exited. Another run in the same process then waited on them.
- **Loading the `debug` package keeps the cache.** It lists the `DEBUG_*` variables when it loads, which made every test depend on every environment variable. Such a test now depends only on the names of the `DEBUG_*` variables.
- **A changed comment or type no longer replays a stale pass of a test that reads source as text.** Files a test reads, including `?raw`, `?url` and `?inline` imports, are hashed byte for byte.
- **Edits are no longer hidden by comment and type stripping.** Some constructs were read wrongly and hashed like a different file: a regular expression taken for a division, a removed type statement joining the lines around it in code without semicolons, a removed interface still named in an export list, `>` in JSX text, a comment above `#!`, a CSS comment holding a line break, a pragma inside a type statement. Where the reading is not certain, the file is now hashed as written.
- **A file changed with the same size and mtime no longer keeps its old digest.** The stat cache also compares ctime and inode. The git blob table is no longer used for `skip-worktree` and `assume-unchanged` files, symbolic links, or repositories with filters or line-ending conversion, where it returned the committed content's digest.
- **More of what a test depends on is tracked.** Symlink targets, entry types and permission bits, directory listings (recursive ones included), files that could be resolved instead of an executed module, `package.json` and `tsconfig.json` below the project, barrels with `export * from`, CommonJS files, `import.meta.glob` in side-effect modules, `vi.importMock`, imports written in non-JavaScript modules, and more `node:fs`, `node:sqlite`, DNS and addon calls. The hooks keep observing after `afterAll` and run before custom environments and parallel setup files.
- **A module loaded only for its side effects is a dependency** when it is loaded by a discarded `import('./x')` or `require('./x')`, as `import './x'` already was.
- **What Vite's main process reads is an input.** The config, `globalSetup`, what plugins read while loading or transforming a module, and the files the config names (`runner`, `environment`, snapshot and diff files).
- **Changing `NODE_OPTIONS`, the config file, the root or the working directory invalidates.** Two config files no longer share cache keys, and `--config` with `--root` and configs in parent directories resolve as in Vitest.
- **The command line is read as Vitest reads it.** An option value can no longer become a test filter, `run` after other options is the subcommand, `vitest dev` watches, and `--coverage.enabled`, `--typecheck.enabled` and `file:line` filters mixed with others are no longer cached. Watch mode on a terminal no longer breaks.
- **A package whose Vitest is installed above its repository root runs.** In a package copied without its monorepo's `.git`, `tc` exited with `vitest binary not found`; it now runs that Vitest, uncached.
- **Vitest before 3.1 runs only the files that need it.** It has no `configureVitest` hook, which `tc` uses to name the exact files. On Vitest before 3.2, what a `beforeAll` cleanup executes last is an input too.
- **Test discovery matches Vitest.** New test files are found in every directory, for custom include patterns, in-source tests and outside the root. A file filter selects every file Vitest would, running one file no longer runs its namesakes, and shards of multi-project suites cover every file exactly once.
- **Report files and machine-readable reporters are complete.** Such runs go to plain Vitest instead of listing only the files that were not cached.
- **Fewer passes that cannot be vouched for are stored.** Nothing is stored when Vitest exits non-zero with no failed file, when bail cut a file short, when coverage is enabled, when the config or `globalSetup` spawns a process or opens a connection, or when a report-writing reporter is configured. `dangerouslyIgnoreUnhandledErrors: true` no longer blocks storing.
- **A dependency deleted, or moved over with an old mtime, during the run can no longer be stored as a pass.** Inputs are compared by change time.
- **Quarantine works with named Vitest projects,** and a failure of a cached pair re-run because another project missed is no longer ignored. Editing a source during `tc verify` or a revalidation no longer quarantines a healthy test, and the list is no longer deleted on a read problem or a format change.
- **`tc verify` exits `1` when it could not finish** (a panic, or a file without a result), and records the events of the Vitest scripts.
- **`tc`'s own cache no longer breaks a run.** An unwritable cache directory, a lock failure, running out of file descriptors (which also deleted valid cache files), an invalid `testcache.json` or a different Vitest launched through the preload now end in plain Vitest or a miss. Two concurrent runs can no longer deadlock on key locks.
- **`tc`'s hooks are less visible to tests.** They no longer obey `hookTimeout`, and `structuredClone(process.env)` no longer throws.
- **`tc clean` no longer deletes files under an active run,** and `--all` removes only what `tc` created in `TESTCACHE_DIR`.
- **Secrets are no longer written in clear.** Environment values were stored in world-readable files: they are now keyed hashes, cache files are private, the run log masks secret-looking arguments, records spawned programs without their arguments and passes the alert line on stdin.
- **Config mistakes are reported.** Unknown keys warn, invalid `exclude` globs are errors, braces and a byte order mark work, and large numbers no longer overflow. `trackJson` no longer treats different lone surrogates as equal.
- **`pnpm vitest` / `yarn vitest` with a package script named `vitest` is no longer taken over.** It dropped the script's flags and could pass where the script fails.
- **The installer and uninstaller are safer.** Symlinked rc files stay links with their mode, a missing end marker changes nothing, the first backup is kept, custom prefixes uninstall, and `tc-shell` keeps working in open shells.
- **The Node preload no longer aborts Node when the `tc` binary is not a program,** and the Claude Code hook calls its own binary by path.
- **Smaller fixes.** `tc doctor` verdicts on the script shell and on missing preloads; lock files are collected; a future `gc.stamp` no longer disables GC; `repo_id` of disabled and passthrough runs; relative `TESTCACHE_DIR`; double counting with projects; run log lines bounded at 32 KiB; the `slow_run` baseline survives log rotation; `scripts/bench.sh` measures plain Vitest as its baseline.

### Added

- **Type tests (`*.test-d.ts`) are cached.** They are keyed on the build info `tsc` writes during Vitest's type check, the dependency graph `tsc` itself uses: every file of the program by default, or the files a type test reaches when `typecheck.ignoreSourceErrors` is set. These files are hashed byte for byte, together with the tsconfig chain, TypeScript's version and the list of file names under the project. The build info is used only when it matches the files on disk. On a suite where 14 of 38 files are type tests, a run with no change went from running those 14 to replaying all 38.
- **One structured log for everything `tc` reports.** Every message, warning and error of a run now goes through one logger that prints it on stderr and stores it in the run's line as an event with the same fields: `time`, `level`, `component`, `code`, `msg`, `attrs` and `count` (repeats are merged). Failures that used to be silent are now events: bookkeeping files that could not be written (statistics, file hashes, test lists, explain records, gc stamp), lock files, unused caches that could not be removed, and the files Vitest gave no result for. The scripts `tc` loads into Vitest report theirs too (a runtime hook that could not be installed, V8 coverage that could not start, a `trackJson` file tracked as a whole), through a file `tc` reads when Vitest exits. The codes are listed in the README.
- **`env` in each run's line:** OS, architecture, CI, Node, Vitest, package manager and config file, so failures in a new repository can be grouped by toolchain.
- **`tc log --run <id>`** shows one run in full, events included; the table has an `ID` column.
- **`trackJson`** in `testcache.json`: JSON files that a test depends on key by key instead of as a whole. A test that reads three keys of a translations file is no longer re-run when another key is added or changed. Enumerating the object, a spread or `JSON.stringify` still make the test depend on the whole object. It is opt-in, because tests then receive a `Proxy` (see the README).
- **`partialReports`** in `testcache.json` keeps caching runs whose report a machine reads, for those who accept a report with only the executed files.
- **`tc log --errors`** keeps the runs where `tc` ended with an error.

### Changed

- **The first run after upgrading runs every file.** The cache format is now `tc/v14` and the normalization version `v4`, so earlier entries are not used; records of older formats are removed. The quarantine list is kept, now as `quarantined.json`.
- **Options and modes `tc` does not model run plain Vitest, uncached,** instead of being guessed at.
- **Vitest runs in your directory and receives the exact test files,** not your path filters.
- **The run log is at `schema_version` 3** (`env`, `events`, `events_dropped`). Its lines carry `run_id` and `end_time`, and times have milliseconds; older lines keep their layout. `TC_VERBOSE=1` prints every event with its component, code and attributes, and the failure of an earlier `alertCommand` is printed as a warning and recorded as an `alert_failed` event.
- **The caches of repositories unused for `maxAgeDays` are deleted** by the daily opportunistic GC and by `tc gc`. Before, only a run in the same repository collected its cache, so a deleted or moved checkout left it behind for good.
- **Lower cost when a file has to run.** tc's worker code is loaded by Node directly, instead of as a Vitest setup file that Vitest transformed and evaluated for each test file. On one suite this cut the extra time of a run with an empty cache from about 17% to 11%.
