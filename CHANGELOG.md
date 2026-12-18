# Changelog

All notable changes to testcache (`tc`) are recorded here.

## Unreleased

### Fixed

- **A pass could be replayed after a change outside the repository root.** A test that ran code outside the detected root (the nearest directory with a `.git`) was keyed without that code. This typically happens in a monorepo copied without `.git`, where a package's sibling packages are outside its root. Such a test is no longer cached, and `tc explain` names the module and the root. Run `git init` at the top of the copy to have those files tracked.
- **Totals no longer hide a test file whose worker crashed.** When a worker dies (out of memory, a native crash), Vitest leaves its file out of its report. The combined total used to read `N passed (N)`. It now counts the file as `without result` and names it.
- **Custom pools no longer fail every test.** A plugin can move tests to a pool that is not one of Vitest's own, such as an edge or worker runtime, where tc's hooks cannot load. Those files now run exactly as without `tc`, are not cached, and `tc explain` gives the reason. A hook that cannot be installed in a worker now marks the test as uncacheable instead of failing it.
- **Type tests are explained.** `*.test-d.ts` files, checked by the TypeScript compiler, were reported as "tc hooks did not load". They are still not cached, and `tc explain` now says why.
- **Loading the `debug` package keeps the cache.** It lists the `DEBUG_*` variables when it loads, which made every test depend on every environment variable. Such a test now depends only on the names of the `DEBUG_*` variables.

### Added

- **`trackJson`** in `testcache.json`: JSON files that a test depends on key by key instead of as a whole. A test that reads three keys of a translations file is no longer re-run when another key is added or changed. Enumerating the object, a spread or `JSON.stringify` still make the test depend on the whole object. It is opt-in, because tests then receive a `Proxy` (see the README).

### Changed

- **Lower cost when a file has to run.** tc's worker code is loaded by Node directly, instead of as a Vitest setup file that Vitest transformed and evaluated for each test file. On one suite this cut the extra time of a run with an empty cache from about 17% to 11%.
- **The cache format version is now `tc/v13`.** Entries written by earlier versions are not used, so the first run after upgrading runs every file.
