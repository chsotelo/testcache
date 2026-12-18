# Changelog

All notable changes to testcache (`tc`) are recorded here.

## Unreleased

### Fixed

- **A run that fails on an error outside any test no longer turns green from the cache.** Vitest fails a run on a promise rejected and never handled, an exception thrown after a test ended, or a type error outside the type tests, while every file passes. `tc` stored those passes, so the next run replayed them and exited 0. Nothing of such a run is stored now, and `tc explain` names the error.
- **A project whose test files Vitest cannot list still gets its test run.** When `vitest list` failed (a config that does not load, a missing dependency), `tc` exited with an error, Vitest never ran, and the run was logged as an internal error of `tc`. It now runs plain Vitest, which shows the error in its own words, and logs the anomaly `discovery_failed`.
- **The reason for a `vitest list` failure is the real one.** Only its first line was kept, which was often a Node warning (`The 'NO_COLOR' env is ignored...`). Warnings, stack frames and dividers are now skipped, and up to three lines are kept.
- **A pass could be replayed after a change outside the repository root.** A test that ran code outside the detected root (the nearest directory with a `.git`) was keyed without that code. This typically happens in a monorepo copied without `.git`, where a package's sibling packages are outside its root. Such a test is no longer cached, and `tc explain` names the module and the root. Run `git init` at the top of the copy to have those files tracked.
- **Totals no longer hide a test file whose worker crashed.** When a worker dies (out of memory, a native crash), Vitest leaves its file out of its report. The combined total used to read `N passed (N)`. It now counts the file as `without result` and names it.
- **Custom pools no longer fail every test.** A plugin can move tests to a pool that is not one of Vitest's own, such as an edge or worker runtime, where tc's hooks cannot load. Those files now run exactly as without `tc`, are not cached, and `tc explain` gives the reason. A hook that cannot be installed in a worker now marks the test as uncacheable instead of failing it.
- **Type tests are explained.** `*.test-d.ts` files, checked by the TypeScript compiler, were reported as "tc hooks did not load". They are still not cached, and `tc explain` now says why.
- **A run that fails after locking its files frees the locks.** When Vitest could not be started (a temporary directory that could not be created, a slot that could not be taken), the locks taken for the files to run stayed held until the process exited. Another run in the same process then waited on them.
- **Loading the `debug` package keeps the cache.** It lists the `DEBUG_*` variables when it loads, which made every test depend on every environment variable. Such a test now depends only on the names of the `DEBUG_*` variables.

### Added

- **Type tests (`*.test-d.ts`) are cached.** They are keyed on the build info `tsc` writes during Vitest's type check, the dependency graph `tsc` itself uses: every file of the program by default, or the files a type test reaches when `typecheck.ignoreSourceErrors` is set. These files are hashed byte for byte, together with the tsconfig chain, TypeScript's version and the list of file names under the project. The build info is used only when it matches the files on disk. On a suite where 14 of 38 files are type tests, a run with no change went from running those 14 to replaying all 38.
- **One structured log for everything `tc` reports.** Every message, warning and error of a run now goes through one logger that prints it on stderr and stores it in the run's line as an event with the same fields: `time`, `level`, `component`, `code`, `msg`, `attrs` and `count` (repeats are merged). Failures that used to be silent are now events: bookkeeping files that could not be written (statistics, file hashes, test lists, explain records, gc stamp), lock files, unused caches that could not be removed, and the files Vitest gave no result for. The scripts `tc` loads into Vitest report theirs too (a runtime hook that could not be installed, V8 coverage that could not start, a `trackJson` file tracked as a whole), through a file `tc` reads when Vitest exits. The codes are listed in the README.
- **`env` in each run's line:** OS, architecture, CI, Node, Vitest, package manager and config file, so failures in a new repository can be grouped by toolchain.
- **`tc log --run <id>`** shows one run in full, events included; the table has an `ID` column.

- **`trackJson`** in `testcache.json`: JSON files that a test depends on key by key instead of as a whole. A test that reads three keys of a translations file is no longer re-run when another key is added or changed. Enumerating the object, a spread or `JSON.stringify` still make the test depend on the whole object. It is opt-in, because tests then receive a `Proxy` (see the README).

### Changed

- The run log is at `schema_version` 3 (`env`, `events`, `events_dropped`). `TC_VERBOSE=1` prints every event with its component, code and attributes. The failure of an earlier `alertCommand` is printed as a warning and recorded as an `alert_failed` event.
- **Run log lines carry `schema_version` (2), `run_id` and `end_time`, and times have milliseconds.** Older lines have no `schema_version` and keep their layout.
- **The caches of repositories unused for `maxAgeDays` are deleted** by the daily opportunistic GC and by `tc gc`. Before, only a run in the same repository collected its cache, so a deleted or moved checkout left it behind for good.

- **Lower cost when a file has to run.** tc's worker code is loaded by Node directly, instead of as a Vitest setup file that Vitest transformed and evaluated for each test file. On one suite this cut the extra time of a run with an empty cache from about 17% to 11%.
- **The cache format version is now `tc/v13`.** Entries written by earlier versions are not used, so the first run after upgrading runs every file.
