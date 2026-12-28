# testcache (`tc`): a test result cache for Vitest

[![License: Apache-2.0](https://img.shields.io/badge/License-Apache_2.0-blue.svg)](LICENSE)

**Skip the Vitest test files whose inputs did not change, the way `go test` does.** `tc` caches each passing test file's result on disk, keyed by everything that file executed and read. It replays the result on the next run. Edit one module and only the test files that ran it run again.

- **Per test file, not per task.** A task cache re-runs the whole suite when one file changes. `tc` keeps every test file whose inputs are unchanged.
- **Coverage-aware, not import-graph based.** Dependencies come from what each file executed at runtime (V8 coverage) plus the files it read, so a barrel file or an unexecuted branch does not invalidate everything that imports it.
- **No repository changes.** Activate it once and `pnpm test`, `npx vitest run` and `vitest related --run` go through `tc` in every project.
- **Careful by default.** A file that spawns processes, opens network connections, reads files modified during the run or runs with `isolate: false` is never cached. A sample of hits is re-run, and `tc verify` re-checks the cache before a merge.
- **A single Go binary**, standard library only. Vitest 3, 4 and 5; npm, pnpm and yarn; macOS and Linux.

## Measured

On real projects:

- **Locally**, a 1,248-file suite: the full run takes about 5 minutes cold. After editing a few modules, the next full run took **19 s**: 1,208 files replayed, 40 run.
- **In CI**, a React app with 563 test files in two Vitest 3 configs, on self-hosted GitHub Actions runners: the two test steps took **3 min 38 s** cold and **1 min 08 s** on the next push, which brought 7 new commits with changes to shared components and 5 more test files. Of 568 files, 465 were replayed and 103 run.
- **The cost**: a file that has to run is slower, because it runs with precise coverage. A run with an empty cache took 8% longer than plain Vitest on the 1,248-file suite, and 8% to 20% longer on smaller ones. Tight loops of small functions can run two to three times slower.

```text
 Test Files  156 passed (156) [tc total: 144 cached + 12 run]
      Tests  2005 passed (2005) [tc total]
tc: 156 files, 144 cached, 12 run, saved 183.2s
```

## Quick start

Requirements: macOS or Linux (x64 or arm64), zsh or bash, Node, and a project using Vitest 3, 4 or 5.

```sh
curl -fsSL https://raw.githubusercontent.com/chsotelo/testcache/main/scripts/get.sh | sh -s -- --global
# open a new shell, then:
tc doctor   # check the install
```

Then run your tests as usual. `--global` edits your shell files and `.npmrc`; see [what it changes](docs/install.md#what-activation-changes).

To try it without changing anything on the machine, leave out `--global` and call the binary:

```sh
curl -fsSL https://raw.githubusercontent.com/chsotelo/testcache/main/scripts/get.sh | sh
~/.local/bin/tc vitest run
```

| Command | Use |
| --- | --- |
| `tc explain <file>` | why a file was not cached |
| `tc log`, `tc report` | what happened, and what was saved |
| `tc verify` | re-run everything and compare with the cache |
| `TC_DISABLE=1` | turn `tc` off for one command |

## How it works

1. **Discover** the test files Vitest would select.
2. **Key** each file on its content, the files it executed or read in its last passing run, the Vitest config, lockfile, versions, flags and the environment variables it read.
3. **Replay** the files whose key matches a stored pass. Hand the rest to one Vitest process, with hooks that record what each file touches.
4. **Store** a file only when it passed and nothing made its result depend on something `tc` cannot track.

When everything is cached, Node does not start, except when the run is picked for [revalidation](docs/commands.md#revalidation-quarantine-and-tc-verify). Details: [how it works](docs/how-it-works.md).

## How it compares

| Tool | What it skips | Decides from | Setup |
| --- | --- | --- | --- |
| `vitest related` / `--changed` | test files that do not import a changed file | static import paths | none |
| Nx, Turborepo | the whole `test` task, only when no input of the package changed | declared task inputs | per workspace |
| [vite-plugin-vitest-cache](https://github.com/raegen/vite-plugin-vitest-cache) | test files whose bundled code is unchanged; Vitest still starts | hash of each test file built by Vite | a plugin in each Vitest config |
| **testcache** | test files whose recorded inputs are unchanged | files each test executed and read, env vars it read, config, lockfile, versions | one install per machine |

They combine: `tc vitest related --run src/a.ts` replays the related files that are cached and runs the rest, and so does `tc vitest run --changed <commit>`.

## CI

```yaml
- uses: actions/cache@v4
  with:
    path: ~/.cache/testcache
    key: testcache-${{ runner.os }}-${{ github.sha }}
    restore-keys: testcache-${{ runner.os }}-
- run: curl -fsSL https://raw.githubusercontent.com/chsotelo/testcache/main/scripts/get.sh | sh -s -- --no-integrations
  env:
    TESTCACHE_VERSION: v0.6.0
- run: npm ci
- run: ~/.local/bin/tc vitest run
```

Pin an exact Node version: it is part of every key. The cache holds test output, and whoever can write it can forge a pass. Read [CI](docs/ci.md) first.

## Limits that matter most

- **Tests that depend on time, randomness or state outside the repository** replay old passes. Exclude them in `testcache.json`.
- **Reads outside the repository and inside `node_modules`** are not tracked, beyond lockfiles, the install marker and the Vitest version.
- **A module a test only loads** is checked by what runs at load. Some errors that stop it from loading (a duplicate `let`, a stray `await`) keep the cached pass.
- **Comments and top-level types are not in the key.** A test that asserts line numbers or a function's source needs `"normalizeHash": false`.
- **Some runs are never cached**: watch mode, `--ui`, `--coverage`, snapshot updates, browser mode.

The full list is in [limits](docs/limits.md).

## Documentation

- [Install](docs/install.md): installer flags, integrations, uninstall
- [CI](docs/ci.md): cache setup, `--changed`, shards
- [Commands](docs/commands.md): every command, output, revalidation
- [Configuration](docs/configuration.md): `testcache.json`, environment variables, cache location
- [How it works](docs/how-it-works.md): keys, what is not cached, discovery, worktrees
- [Limits](docs/limits.md)
- [Run log](docs/run-log.md): log, anomalies, events, `tc report`, alerts
- [Security](docs/security.md)
- [Development](docs/development.md): tests, fixtures, release
- [Changelog](CHANGELOG.md)

## License

Licensed under the [Apache License, Version 2.0](LICENSE). See [NOTICE](NOTICE).
