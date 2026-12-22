# testcache (`tc`): a test result cache for Vitest

[![License: Apache-2.0](https://img.shields.io/badge/License-Apache_2.0-blue.svg)](LICENSE)

**Skip the Vitest test files whose inputs did not change, the way `go test` does.** `tc` caches each passing test file's result on disk, keyed by everything that file actually executed and read, and replays it on the next run without starting Node or Vitest. Edit one module and only the test files that ran it run again; the rest come back from the cache in milliseconds.

- **Per test file, not per task.** Nx and Turborepo cache a whole `test` task: change one file and the whole suite runs again. `tc` keeps every test file whose inputs are unchanged.
- **Coverage-aware, not import-graph based.** Dependencies come from what each file executed at runtime (V8 coverage) plus the files it read, so a barrel file or an unexecuted branch does not invalidate everything that imports it.
- **Zero changes to your repositories.** After a one-time install, `pnpm test`, `npx vitest run`, `pnpm vitest run src/x` and `vitest related --run` go through `tc` in every project, for you and for coding agents.
- **Safe by default.** A file that spawns processes, opens network connections, reads files modified during the run, or runs with `isolate: false` is never cached. A small sample of hits is re-run to catch flaky or under-tracked tests, and `tc verify` re-checks the whole cache before a merge.
- **A single Go binary**, standard library only. Works with Vitest 3.x, 4.x and 5.x, npm, pnpm and yarn.

Measured on real projects:

- **Locally**, a 1,248-file suite: the full run takes about 5 minutes cold; after editing a few modules, the next full run took **19 s**, with 1,208 files replayed from the cache and 40 run.
- **In CI**, a React app with 563 test files in two Vitest 3 configs, on a pool of self-hosted GitHub Actions runners: the two test steps took **3 min 38 s** cold and **1 min 08 s** on the next push, which brought in 7 new commits with changes to shared components and 5 more test files; of the 568 files, 465 were replayed and 103 run (see [In CI](#in-ci)).

```text
 Test Files  156 passed (156) [tc total: 144 cached + 12 run]
      Tests  2005 passed (2005) [tc total]
tc: 156 files, 144 cached, 12 run, saved 183.2s
```

## Quick start

Requirements: macOS or Linux (x64 or arm64), zsh or bash, Node, and a project using Vitest 3, 4 or 5.

```sh
curl -fsSL https://raw.githubusercontent.com/chsotelo/testcache/main/scripts/get.sh | sh
# open a new shell, then:
tc doctor   # check the install
```

Then run your tests as usual (`pnpm test`, `npx vitest run`, ...): every project on the machine goes through `tc`, with no change to any repository. `tc log` shows what happened, `tc explain <file>` why a file was not cached, and `TC_DISABLE=1` turns `tc` off for one command.

To install only the binary and call it yourself (`tc vitest run`), without changing your shell or `.npmrc`: `curl ... | sh -s -- --no-integrations`. That is also how to use it in CI (see [In CI](#in-ci)).

On Linux, `tc` is also the name of the iproute2 traffic-control tool (`/usr/sbin/tc`). The integrations call testcache's binary by its full path, so they are not affected; when you type `tc` yourself, keep `~/.local/bin` ahead of `/usr/sbin` in `PATH`.

## How it works

1. **Discover**: `tc` finds the test files Vitest would select. It asks Vitest where it looks, then answers from its own cache, so a full hit never starts Node (see [Discovery cache](#how-cache-keys-are-computed)).
2. **Key**: each file's key hashes the test file, the content of every file it executed or read in its last passing run, the Vitest config, lockfile, Node and Vitest versions, cache-relevant flags and the environment variables the run read.
3. **Replay or run**: files whose key matches a stored pass are replayed; the rest are handed to one Vitest process, with tc's hooks recording what each file executes and touches.
4. **Store**: a file is stored only when it passed and nothing made its result depend on something `tc` cannot track.

The details are in [How cache keys are computed](#how-cache-keys-are-computed), [When a pass is not cached](#when-a-pass-is-not-cached) and [Limits](#limits).

## How it compares

| Tool | What it skips | Decides from | Setup |
| --- | --- | --- | --- |
| `vitest related` / `--changed` | test files that do not import a changed file | static import paths | none |
| Nx, Turborepo | the whole `test` task, only when no input of the package changed | declared task inputs | per workspace |
| [vite-plugin-vitest-cache](https://github.com/raegen/vite-plugin-vitest-cache) | test files whose bundled code is unchanged; Vitest still starts | hash of each test file built by Vite | a plugin in each Vitest config |
| **testcache** | test files whose recorded inputs are unchanged; a full hit never starts Node | files each test executed (V8 coverage) and read, env vars it read, config, lockfile, versions | one install per machine |

They also combine: `tc vitest related --run src/a.ts` replays the related files that are cached and runs the rest, and so does `tc vitest run --changed <commit>`.

---

## Install

### Machine-wide

```sh
curl -fsSL https://raw.githubusercontent.com/chsotelo/testcache/main/scripts/get.sh | sh
```

`get.sh` downloads the release archive for your system from GitHub Releases, checks it against the release's `checksums.txt`, and runs the `scripts/install.sh` inside it. Arguments after `sh -s --` go to that installer (`curl ... | sh -s -- --no-integrations`); `TESTCACHE_VERSION=v1.2.3` picks a release instead of the latest.

From a source checkout (needs Go 1.26+):

```sh
git clone https://github.com/chsotelo/testcache.git && cd testcache
./scripts/install.sh
```

The installer uses the prebuilt `bin/tc` of a release archive, or, in a source checkout, builds `./cmd/tc` with `-trimpath` and stamps `main.version` from `git describe --always --dirty` (falling back to `dev` if `git` is unavailable). It checks the binary, installs it to `${PREFIX:-$HOME/.local}/bin/tc` plus the link `tc-shell -> tc`, and keeps a copy of the uninstaller and of `rcblock.sh` (shared by both scripts) in `<prefix>/lib/testcache`.

**Installing activates tc machine-wide.** From then on every Vitest single run goes through `tc`, in every repository, with no repository change, however it is started:

- a package script that is exactly one Vitest single run (`pnpm test`, `npm test`, `pnpm run test`, ... when the script is `vitest run`) is served by the [script shell](#script-shell-for-npm-and-pnpm-tc-shell); every other script runs in `/bin/sh` unchanged;
- any other launch of the Vitest CLI (`pnpm vitest run`, `pnpm exec vitest run`, `npx vitest run`, `yarn vitest run`, `node_modules/.bin/vitest run`, inside `&&` chains, pipes or `timeout`) is handed to `tc` by the [Node preload](#node-preload).

The installer:

- writes a marked block to `~/.zshenv` (or `$ZDOTDIR/.zshenv`), and also to `~/.bashrc` when your login shell is bash, putting `<prefix>/bin` on `PATH` when it is not there yet, exporting `pnpm_config_script_shell` (pnpm 11 reads the script shell only from the environment) and adding `--require <prefix>/lib/testcache/node-preload.cjs` to `NODE_OPTIONS`. A symlinked rc file (dotfiles) is edited where it points to, keeping its mode. The block is replaced in place on reinstall. `<rc>.tc-backup` is written once, with the file as it was without any tc block, and never overwritten. If a begin marker has no end marker, the installer and the uninstaller stop before changing anything and say how to repair it;
- sets `script-shell` in the user `.npmrc` (npm, pnpm 9/10), unless another script shell is already configured there, which it leaves alone;
- writes the preload to `<prefix>/lib/testcache/node-preload.cjs` after checking it in a real Node process.

Re-running it is idempotent. Open a new shell after installing, and run `tc doctor` to check the result. Turn tc off for one command or one shell with `TC_DISABLE=1`. `./scripts/install.sh --no-node-preload` activates the script shell only; `--no-integrations` installs the binary only.

Override the destination prefix with `PREFIX`:

```sh
PREFIX=/usr/local ./scripts/install.sh
```

Build manually without installing:

```sh
go build -trimpath -o tc ./cmd/tc
```

Uninstall:

```sh
~/.local/lib/testcache/uninstall.sh                # removes the ~/.zshenv and ~/.bashrc blocks and the .npmrc entry, then tc
~/.local/lib/testcache/uninstall.sh --keep-binary  # deactivates only
```

The installed `<prefix>/lib/testcache/uninstall.sh` removes the prefix it lives in, so a custom `PREFIX` needs nothing. `./scripts/uninstall.sh`, the same script run from a checkout or a release archive, takes `PREFIX` (default `~/.local`).

`tc-shell` is replaced by a two-line script that runs `/bin/sh`, so shells opened before the uninstall keep running package scripts. Delete it once they are closed.

The integrations are reverted before the binaries are removed. If `tc-shell` is still referenced somewhere the uninstaller did not write (a line added by hand), it stops and keeps the binaries, because every npm/pnpm script would otherwise fail. The preload file is emptied rather than deleted: a shell opened while tc was active still names it in `NODE_OPTIONS`, and Node refuses to start when a `--require`d file is missing. Delete it once those shells are closed.

### In CI

Install the binary only, and keep the cache directory between jobs with your CI's cache. GitHub Actions:

```yaml
- uses: actions/cache@v4
  with:
    path: ~/.cache/testcache
    key: testcache-${{ runner.os }}-${{ github.sha }}
    restore-keys: testcache-${{ runner.os }}-
- run: curl -fsSL https://raw.githubusercontent.com/chsotelo/testcache/main/scripts/get.sh | sh -s -- --no-integrations
- run: npm ci
- run: ~/.local/bin/tc vitest run
```

Each job restores the newest cache and saves its own under a new key. A fresh clone, a fresh `node_modules` and a new runner do not matter: keys are built from content and repo-relative paths, and the Node binary is identified by its version. The repository is identified by where its checkout lives, which is the same from one job to the next on GitHub-hosted runners, GitLab CI and CircleCI. A pool of self-hosted runners usually clones into a different directory per runner: set `TESTCACHE_REPO_ID` (for example to `${{ github.repository }}`) so every clone uses the same cache, and give `actions/cache` a `path` that is the same on every runner, since its cache version depends on it. `CI=true` is part of every key, so CI and local runs keep separate entries. Pin a release with `TESTCACHE_VERSION=v1.2.3` in the environment of the install step.

**Which cache a run starts from.** On GitHub Actions a cache saved by a pull request is visible to later runs of that pull request only; a new pull request sees the caches of its base branch. If the workflow runs on pull requests only, every first run of a pull request is cold. Run it on pushes to the base branch too (`on: push: branches: [main]`): that run is incremental, since it starts from the previous push's cache, and it stores the cache every new pull request starts from. Only code that reached the base branch writes that shared cache: a pull request cannot put results into another one's.

**Only the tests a change affects.** A workflow that runs `vitest run --changed <base>` can run `tc vitest run --changed <base>` instead. tc lists the changed files the way Vitest's git provider does (changed since the merge base with `<base>`, staged, modified and untracked) and takes the `related` path: the affected files with a cached pass are replayed, and the others go to Vitest, which picks the affected ones among them. A cold run therefore runs what `--changed` runs. On a later push of the same pull request, with the cache of the previous run restored, an affected file runs only if its inputs changed since its cached pass, where plain `--changed <base>` reruns everything affected since the base. The run goes to Vitest uncached with test filters, without `run` or `--run`, with an empty `--changed=` or a `true`/`false`/`yes`/`no` value, and when git fails (no repository, unknown commit), so Vitest reports it. A custom `vcsProvider` (Vitest 4 and later) is not consulted: tc asks git.

**Shards.** `tc vitest run --shard=<index>/<count>` gives each shard the files Vitest's default sequencer would give it: the files sorted by the SHA-1 of their path (from the root config's root, also with projects and whatever the cache holds; `--project` is applied before the split), cut into `count` ranges (Vitest 3 and Vitest 4+ cut them differently, and tc follows the installed version). Each shard replays its own cached files and hands only its own uncached ones to Vitest, as a file list without `--shard`. The split depends on the file list alone, never on what a shard has cached, so the shards cover every file exactly once even when their caches differ. `--shard` is not part of any key: a result stored by one shard serves another one, a run without shards and a local run alike. With more shards than files tc hands the run to Vitest unchanged, which reports the error. A config with its own sequencer (`sequence.sequencer`) gets the default split: every file is still covered exactly once, but a shard may hold other files than that sequencer would give it. Keep one cache per shard:

```yaml
strategy:
  matrix:
    shard: [1, 2, 3, 4]
steps:
  # checkout, Node and dependencies as usual, then:
  - run: curl -fsSL https://raw.githubusercontent.com/chsotelo/testcache/main/scripts/get.sh | sh -s -- --no-integrations
  - uses: actions/cache@v4
    with:
      path: ~/.cache/testcache
      key: testcache-shard${{ matrix.shard }}-${{ github.sha }}
      restore-keys: testcache-shard${{ matrix.shard }}-
  - run: ~/.local/bin/tc vitest run --shard=${{ matrix.shard }}/4
```

---

## Commands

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

Cache inspection, verification, maintenance, and metadata commands:

| Command | Description |
| --- | --- |
| `tc vitest [--no-cache] [--no-revalidate] [vitest args] [files...]` | Run Vitest with per-file caching; exit code matches Vitest (`0` on full hit). |
| `tc explain [vitest args] [files...]` | Inspect cache status (`cached` or `not cached (<reason>)`) in pure Go without starting Node. |
| `tc verify [vitest args] [files...]` | Pre-merge safety net: run selected files (default: all discovered) with no cache, compare against cached entries for the current keys, delete and quarantine stale entries. See [Revalidation and verification](#revalidation-sampling-quarantine--tc-verify). |
| `tc quarantine [--clear <file>]` | List quarantined test files (with date and failing test names). With Vitest projects each line reads `[project] file`. `--clear <file>` releases the file in every project; `--clear "[project] file"` releases one pair. |
| `tc log [-n <runs>] [--anomalies] [--errors] [--repo <path>] [--json] [--run <id>]` | Show the last runs from the [run log](#run-log-and-anomalies) (default 20) as a table; `--anomalies` keeps the flagged ones, `--errors` keeps the runs where `tc` ended with an error, usage errors included (what `tc doctor` counts), `--repo .` the current repository, `--json` prints the raw lines, `--run <id>` shows the runs whose id starts with `<id>` in full, events included. |
| `tc doctor` | Check the install: binary, `TC_DISABLE`, script shell, Node preload (file and `NODE_OPTIONS`), failures the preload logged, and the last runs by how they reached `tc`. Exits `1` when a configured script shell (environment or user `.npmrc`) or a configured preload does not exist. Another existing shell is not a failure: it is reported as `tc is not active` for that package manager. |
| `tc stats` | Show repo ID, cache directory, cumulative hits/misses, time saved, entry count, and cache size. |
| `tc gc` | Run blocking garbage collection (`maxAgeDays`, `maxCacheBytes` LRU eviction) and clean stale temp/run files. |
| `tc clean [--all]` | Clear the cache of the current repository, or of all repositories under the cache root with `--all`. Only what `tc` created is removed; the root directory is removed only if nothing else is left in it. A repository that a run of any checkout is using is left alone and `tc clean` exits `1`. |
| `tc --version` (`tc version`, `-v`) | Print the `tc` binary version. |
| `tc help` (`--help`, `-h`) | Print CLI usage. |

### Arguments

`tc` parses arguments the way Vitest does: `--kebab-case` equals `--camelCase`, `--x=v` and `--x v` are the same, `--no-x` negates, and the subcommand is the first positional wherever it stands (`vitest --mode test run`).

`tc` models a fixed list of Vitest options. Any other option, a spelling it does not model, a repeated scalar option or an option your Vitest major does not have sends the run to plain Vitest unchanged (not cached). `TC_VERBOSE=1` says which word did it. The modes that are never cached are listed in [Limits](#limits).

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

Setting `TC_VERBOSE=1` prints every [event](#events) of the run to `stderr`, the debug ones included: one line per phase, and after the message of each stored event its component, code and attributes in brackets.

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
- why a pass was not stored (see [When a pass is not cached](#when-a-pass-is-not-cached)), e.g. `modified during the run or less than 2s before it: <path>`, `changed during the run: <path>`, `removed during the run: <path>`, `spawned a process: <program>` (the program only, never its arguments), `network access: <host:port>`, `tc hooks did not load for this file`, `could not read a file the test depends on: <path>`, `vitest config disables isolation (isolate: false)`, `node version mismatch`

### Revalidation Sampling, Quarantine & `tc verify`

- **Revalidation sampling (`revalidateRate`)**: on every `tc vitest` run, each cache hit is randomly re-run with probability `revalidateRate` (default `0.02`; disable for one run with `--no-revalidate`). Passing re-runs update the cache as usual.
- **Quarantine**: if a re-run of a cached passing entry fails with identical inputs, `tc` deletes the entry, prints a warning, and records the file (per project) in `quarantined.json` with the date and failing test names. This covers revalidations, `tc verify`, and a cached pair that Vitest runs again because the same file missed in another project. Before calling the inputs identical, `tc` recomputes the key after the run and applies the checks it applies before storing a pass; if an input changed meanwhile the failure is **inconclusive**: the entry is dropped and nothing is quarantined. Quarantined files always run uncached until released with `tc quarantine --clear <file>`. The list survives cache format changes. If it cannot be read, no file is taken from the cache in that run; if it cannot be parsed it is renamed to `*.corrupt`, with a warning, and every file runs that time.
- **Pre-merge verification (`tc verify`)**: runs all discovered (or selected) test files uncached, compares each file's result against the cached entry for the same current key, and reports checked files, agreeing cached entries, **stale entries** (cached pass, now fails, same key: deleted and quarantined), new failures without an entry, `not verified` files (Vitest reported nothing about them) and `inconclusive (inputs changed during the run)` files. It exits `0` only when every selected file was compared, nothing is stale or failing and Vitest exited `0`. A panic of `tc` exits `1`: plain Vitest never stands in for a verification.

---

## How Cache Keys Are Computed

`tc` uses a two-level SHA-256 scheme modeled on Go's test cache:

1. **Base key (`baseKey`)** — SHA-256 of:
   - Cache format version (`tc/v14`) and normalization algorithm version (`v4` when `normalizeHash` is enabled)
   - Runner name (`vitest`) and Vitest version (from `node_modules/vitest/package.json`)
   - Node version (`node --version`, cached on disk so hits never spawn `node`). A real binary is identified by `(resolvedNodePath, size, mtime)`. A version-manager shim (volta, asdf, mise: a script, or a binary not named `node`) is one file standing for many versions, so its identity also includes the content of every `.nvmrc`, `.node-version`, `.tool-versions`, `mise.toml`, `.mise.toml` and `package.json` in the project directory and its ancestors, plus `ASDF_NODEJS_VERSION`, `MISE_NODE_VERSION` and `VOLTA_HOME`; `node --version` is run from the project directory. nvm and fnm put the real binary on `PATH`, so a version switch changes the resolved path.
   - Merged `testcache.json` configuration hash (excluding GC bounds `maxCacheBytes` and `maxAgeDays`)
   - **Project files**, looked up in the project directory and every ancestor up to the repo root:
     - `vitest.config.*`, `vite.config.*`, `vitest.workspace.*`
     - `package.json`, `package-lock.json`, `npm-shrinkwrap.json`, `pnpm-lock.yaml`, `yarn.lock`, `bun.lockb`, `bun.lock`
     - the install marker the package manager rewrites whenever `node_modules` changes: `node_modules/.modules.yaml` (pnpm), `node_modules/.package-lock.json` (npm), `node_modules/.yarn-state.yml`, `node_modules/.yarn-integrity`
     - `tsconfig*.json` and `jsconfig.json`, plus every local file reached through their `extends` chain
     - `postcss.config.*`, `.postcssrc*`, `tailwind.config.*`, `babel.config.*`, `.babelrc*`, `.browserslistrc`
     - every file under `patches/`
     - `.env`, `.env.local`, `.env.<mode>`, `.env.<mode>.local` in the project directory and in the config's `envDir`
   - **Main-process inputs**: what the last run saw Vite's main process read, where the worker hooks cannot see it. They are recorded per (project, config file, mode) and hashed into the key from then on:
     - the local files the config imports (transitively)
     - files, directory listings and environment variables that the config and `globalSetup` read, and what plugins read while loading or transforming a module (CSS `@import`, Sass partials, data files)
     - files named by the config (`runner`, `environment`, `snapshotSerializers`, `snapshotEnvironment`, `diff`) and their imports
     - `globalSetup` files and every project file they import
     - configured `setupFiles`
     - the environment variables read by name while the config loads. Vite's `loadEnv` copies the whole environment whatever the prefix, so its result is tracked key by key instead: a variable counts when the config, or one of its plugins later in the run, reads that key from the object `loadEnv` returned. Variables the config never uses (session ids, `SHLVL`, `npm_lifecycle_*`, ...) stay out of the key, so two shells or two agent sessions share cached results
   - How Vitest is started: the repo-relative path of the config file it uses (or "none"), the project root and the directory it runs in
   - Cacheable Vitest CLI flags (presentation and worker flags such as `--reporter`, `--maxWorkers`, `--color`, and `--silent` are excluded; `--project` selects pairs and is not part of the key, so a full-run entry serves a filtered run)
   - **Vitest project**, when the config declares projects: the project name and a hash of that project's resolved config (name, root, dir, environment, setupFiles, include/exclude, define, alias, pool, sequence). A suite without projects omits the field, so its keys stay what they were. A project that loads its own setup file or config file hashes those into its own key, not into every other project's
   - Test file repo-relative path and content hash
   - Allowlisted environment variables: `NODE_ENV`, `CI`, `TZ`, `LANG`, `LC_ALL`, `LC_MESSAGES`, all `VITE_*` and `VITEST_*` variables, any keys listed in `testcache.json` `env`, `NODE_OPTIONS` (without tc's own `--require .../testcache/node-preload.cjs`, whitespace normalised), and the system time zone (the target of `/etc/localtime`, or a hash of the file when it is not a symlink)

2. **Full key (`fullKey`)** — `SHA-256(baseKey, deps, runtimeEnv)` using the dependency record `deps/<baseKey>.json` saved by the test file's last passing run. Each dependency has a kind, which decides what has to stay the same: a module (content, normalized when it is source code), a file read (raw bytes), a directory listing (names and types), a recursive listing, a type and mode, a symlink target, or a resolution (shadowing files and manifests).
   - **Executed files (V8 coverage)**: project JS/TS files actually executed during the test, collected via `node:inspector/promises` (`Profiler.startPreciseCoverage` with `{ callCount: false, detailed: false }`). If V8 coverage is unavailable, `tc` falls back to Vite's static imported module graph and marks the cached output with `[fallback: static import graph]`.
   - **Filesystem reads**: repo-internal paths accessed via `node:fs` or `node:fs/promises` (`readFile*`, `open`, `createReadStream`, `copyFile`, `cp`, `readdir*`, `opendir*`, `stat*`/`lstat*`, `exists*`, `access*`, `readlink`, `realpath`), `process.loadEnvFile`, `node:sqlite` and native addons, reads below `.git` included. Files a test reads are hashed byte for byte (also `?raw`, `?url` and `?inline` imports). `stat`, `lstat` and `access` depend on the entry's type and permission bits. Directory listings include each entry's type, recursive listings cover the whole tree, and `readdirSync('.')` at the repository root counts. Absent paths are recorded as `"missing"`, so creating them later invalidates the entry. The hooks keep observing after `afterAll` (cleanups, `aroundAll`), and run before custom environments and parallel setup files. `os.homedir` and `dns` `resolve*`/`Resolver` calls are observed too.
   - **Symlinks**: a path read through a link depends on where the link leads, and git-tracked links that lead to an executed module are inputs too.
   - **Module resolution**: a file that could be resolved instead of an executed module (`foo.js` next to `foo.ts`, `foo.ts` next to `foo/index.ts`), and `package.json`, `tsconfig.json` and `jsconfig.json` in the directories below the project.
   - **Modules coverage does not show**: barrels with `export * from`, CommonJS files (`.cjs`, `.cts`, or required), `import.meta.glob` in side-effect modules, `vi.importMock`, and imports written in non-JavaScript modules (after your plugins compile them).
   - **Snapshots**: default `<dir>/__snapshots__/<file>.snap` (present or absent), custom `snapshotPath`, and `toMatchFileSnapshot(...)` targets.
   - **Runtime environment reads**: `process.env` keys whose value was read during test execution (captured via a `Proxy`): `process.env.X`, `'X' in process.env`, a descriptor or `hasOwn` check by name, and every key when the environment is copied (`{ ...process.env }`, `Object.entries`). Listing the environment (`Object.keys(process.env)`, `for...in`, a spread) reads no value by itself, but the test now depends on **which variables exist**: the sorted list of names becomes part of its key. A variable that appears or disappears re-runs that test, a changed value of a variable it never read does not, and the result for each set of names is kept, so alternating between two ways of starting Vitest (`pnpm test` adds `npm_lifecycle_*`, a plain binary does not) costs one run each and hits afterwards. One listing is narrower: the one the `debug` package makes when it loads (`Object.keys(process.env).filter(key => /^debug_/i.test(key))`). When it comes from `node_modules/debug/src/node.js` and that file's text shows that filter and no other use of the whole environment, the test depends on the names of the `DEBUG_*` variables only, so a git hook, another terminal or an agent with other variables keeps the cache. `TC_INVOKED_BY`, `TC_NODE_PRELOAD_ACTIVE`, `TC_VITEST_ENTRY` and `TC_DISABLE` are tc's own: they are removed from (or constant in) the environment of the Vitest tc starts and never count.
   - **Side-effect imports**: the target of every `import './x'` / `import {} from './x'` (no bindings) in a module the test loaded, and of a load whose result is discarded (`import('./x')`, `await import('./x')`, `void import('./x')` or `require('./x')` as a statement, `.then(() => ...)` with no parameter, `Promise.all([...])`). Such a module is loaded for what its top level does, so coverage may show no executed function in it.
   - **`__mocks__` candidates**: for every `vi.mock(path)` / `vi.doMock(path)` without a factory function in a loaded module, the path Vitest would redirect to if it existed: `<dir>/__mocks__/<file>` for a project module, the directory `<root>/__mocks__/<dir of specifier>` for a package or builtin. Recorded present or missing, so creating the mock invalidates.

   **Comment-insensitive dependency hashing**: when `normalizeHash` is enabled (the default), executed modules and test files with `.js`, `.jsx`, `.mjs`, `.cjs`, `.ts`, `.tsx`, `.mts`, `.cts`, and `.css` extensions are hashed after a Go lexer strips non-meaningful comments and collapses multi-line whitespace runs into single `\n` (preserving single-line spaces, ASI newlines, string/template/regex literals, `url(...)` in CSS, JSX children text, `#!` hashbangs, and meaningful comments). A JS/TS comment is meaningful when it starts with `!` (`/*! ... */`), carries a `#__` annotation or a source map directive (`#__PURE__`, `//# sourceMappingURL=`), or holds any `@` tag that is not a documentation tag: `@vitest-environment`, `@jsx`, `@jsxImportSource`, `@vite-ignore`, `@__PURE__` and unknown tags all count. JSDoc and TypeScript documentation tags (`@param`, `@returns`, `@type`, `@typedef`, `@deprecated`, `@see`, `@example`, `@ts-check`, `@ts-expect-error`, ...) do not change what the code does (see [Limits](#limits) for line numbers and `toString`), so editing a documentation comment keeps the cache; type tests, which `tsc` checks, hash their files byte for byte instead. In CSS any comment with `@` or `#` stays meaningful. A `{/* ... */}` JSX child alone on its line is dropped when a tag or an expression sits on one side of it, since JSX discards the whitespace around it; between two lines of one text it stays, because it splits that text into two children. In TypeScript files (`.ts`, `.tsx`, `.mts`, `.cts`) the top-level type-only statements are dropped too: `import type ...`, `export type ...`, type aliases and interfaces. They leave nothing in the code that runs, so moving a type between files or editing an interface changes no key. Types inside functions, inline `import { type A }` and annotations are hashed as written, and so is a statement whose end is unclear, one that holds a comment or an environment pragma, and one that declares a name an `export { ... }` list, `export default` or `export =` mentions. Removing a statement never joins the lines around it: where they could read as one expression (no semicolon, next line starting with `(`, `[`, a template and so on) the boundary is kept, and a file whose only `import`/`export` were type-only keeps being a module. The lexer has no parser behind it, so where it cannot be sure it keeps more: a file is hashed byte for byte after a lexing error or an unterminated literal, an ambiguous JSX context, `>` or `}` in JSX text, a `#!` that is not at the very start, an HTML-like comment (`<!--`), or a `/` or `<` that could be read two ways and where the reading matters (after a `}` that may end a value, after `of`, `yield`, `await` or `>`, or at the start of a line that follows a value). The reason is logged under `TC_VERBOSE=1`. Normalization never applies to a file a test reads.

   **Other files** hash as the SHA-256 of their bytes, cached in `filehashes.json` by `(path, size, mtime, ctime, inode)`: an edit that restores size and mtime (generators, archive tools, `rsync -t`) still changes ctime. A file changed less than two seconds ago is always read. For a tracked, unmodified file the digest is also found by its git blob id (`git ls-files -s`) in a table kept in the same file. The table only learns content that hashes to that blob id, and it is not used for symbolic links, submodules, `skip-worktree` or `assume-unchanged` files, nor in a repository where git converts content: `core.autocrlf`, `core.eol=crlf`, `core.checkStat=minimal`, `core.trustctime=false`, or a `text`, `eol`, `crlf`, `filter`, `ident` or `working-tree-encoding` attribute in any `.gitattributes`, `.git/info/attributes` or the user attributes file (so git-lfs and git-crypt repositories read their files). The same content always gives the same hash: committing a file, or having it clean in one checkout and edited to the same bytes in another, changes no key.

3. **Discovery cache**: on a cold miss, `tc` asks Vitest where it looks (root, `dir`, `include`, `includeSource`, the type check include, the globs of each project), walks all of it, skipping only `node_modules`, `.git` and tc's cache directory, and runs `vitest list --filesOnly --json`. The list is cached under `discovery/<key>.json`, keyed by format version, config and project hashes, discovery flags, environment and the matching files on disk, so a new or removed file matching those patterns, in any directory (`build`, `dist`, `coverage`, outside the root), lists again. With `includeSource`, files are read to see whether they contain `import.meta.vitest`. The first run of a config starts Node twice more than a warm one (config scope and `vitest list`). A stored list is reused only after a run has reported what the config read; suites that can never be stored (for example `isolate: false`) list on every run. Cache hits do not start Node.

---

### Type tests (`*.test-d.ts`)

A type test is checked by `tsc`, never run, so no worker sees what it reads. Vitest runs `tsc --incremental`, and the build info `tsc` writes (`tsconfig.tmp.tsbuildinfo` in the `vitest` package) is `tsc`'s own dependency graph: every file of the program, the sha256 of each, the files each one references and the files that affect the global scope. `tc` keys a passing type test on it:

- **The files**: by default Vitest fails the run on a type error anywhere in the program ("Unhandled Source Error"), so a type test depends on every file of the program, including `node_modules` and TypeScript's `lib` files. With `typecheck.ignoreSourceErrors` only its own result counts, and it depends on the files it reaches through imports and references plus every file that affects the global scope.
- **Byte for byte**: these files are hashed without normalization. `tsc` reads comments (`// @ts-expect-error`, `/// <reference>`) and the type-only statements that normalization drops.
- **The tsconfig**: the file `tsc` uses (`typecheck.tsconfig`, or the nearest `tsconfig.json` above the project root), every file it `extends`, the places where a nearer `tsconfig.json` would take its place, and TypeScript's `package.json`.
- **New files**: the list of file names under the project root, and under each directory outside it that holds files of the program. A new file can change what an import resolves to or declare something global, and the recorded graph does not show it yet.

The build info is used only when it describes the files on disk: every file of the project in it must have the sha256 it records, and the type test must be one of its root files. The type test is otherwise run and not stored, with the reason in `tc explain`. So is every type test of a run whose type checker is not `tsc`, that sets `typecheck.build`, that runs type tests in more than one project (they share one build info file), that runs under Yarn PnP, or whose build info was written by TypeScript 7, whose file versions are not sha256.

Vitest 3 runs the `tsc` it finds on the `PATH`. Run it through `npm test` (or with `node_modules/.bin` first on the `PATH`) so the project's own TypeScript checks the type tests.

## When a pass is not cached

`tc` prefers running a test again over replaying a pass it cannot vouch for. A passing file is run but **not stored** when:

- **An input changed during the run, or too close to it.** The test file, every known dependency and every project file are hashed before Vitest starts and again after it exits (git state is re-read in between). The pass is dropped if any of them differs, or if the test file, any dependency or any project file has a change time (ctime) later than *run start − 2s*: such a file may have been written, moved or copied into place after the test read it. The change time cannot be set back, so `mv`, `cp -p` and `rsync` with old modification times are caught, and a file dated in the future is cached once it has rested. A path that was there before the run when the test or Vite read it, and is gone afterwards, drops the pass; a file the run made for itself and removed does not. Editing, `chmod`-ing or checking out a file and running `tc` within two seconds costs one extra run.
- **The test, the config or a `globalSetup` file spawned a process or opened a network connection** (`child_process`, `worker_threads`, `net`, `dgram`, `dns`). A TCP or Unix-socket connection counts when it reaches Node's native handle, refused or not. A request answered by a mock does not, including libraries that intercept at the socket (MSW 3 calls `net.Socket.prototype.connect` for every mocked request without opening anything). One worker thread is allowed: the transport thread of `thread-stream`, which `pino` starts to write logs, when the worker script, the module it loads and every transport `target` resolve to installed packages (pinned by the lockfile and the install marker). A transport written in the project, a relative or unresolvable target, or any other worker keeps the file uncached. What that thread reads from the environment is not tracked.
- **A Vitest project tc cannot represent.** A cache entry stands for one (project, test file) pair, so two projects that run the same file keep two results. A project is run and not cached, and `tc explain` names it, when it has no unique name, uses browser mode, a vm pool, `isolate: false` or `sequence.shuffle`, or when its resolved config could not be read. The other projects of the same run are cached. The whole run is left uncached only when several unnamed projects cannot be told apart, or projects were declared and none resolved.
- **`tc`'s worker hooks did not load for the file**: there is no record of what it read.
- **`tc` could not read something the test depends on** (for example a path inside a directory it has no permission to enter). `tc explain` names the path. A path that merely does not exist is an ordinary input: the test is cached, and re-run when the path appears.
- **Vitest's on-disk transform cache is on** (`fsModuleCache`, the default from Vitest 5; `experimental.fsModuleCache` in 4.x). A module served from it never reaches a plugin's transform hook, where tc reads `import.meta.glob` calls, bare imports and factory-less `vi.mock` calls. tc switches it off for the runs it starts, so this only happens when the flag is forced on.
- **The resolved Vitest config gives up per-file attribution**: `isolate: false` (also `--no-isolate`, `--isolate=false`, `poolOptions.<pool>.isolate: false`), a vm pool (`vmThreads`, `vmForks`), or `sequence.shuffle`. The whole project then always runs.
- **The Node version Vitest reported differs from the one in the cache keys.** The stored version is forgotten and resolved again on the next run.
- **Vitest did not report its main-process inputs**, or the run was interrupted.
- **The run reported an error outside any test.** Vitest fails a run on an error no test file owns (a promise rejected and never handled, an exception thrown after a test ended, a type error outside the type tests) while every file passes. Nothing of that run is stored: a replayed pass would hide the error. With `dangerouslyIgnoreUnhandledErrors: true` Vitest passes such a run, and it is stored.
- **Vitest exited non-zero although no file failed**, or `bail` or a cancel cut the file short.
- **Coverage is enabled**, by the config or the CLI: a replayed file would be missing from the report and its thresholds. `tc` adds no hooks to such a run.
- **A reporter other than the console ones is configured** (see [Reports](#reports)), unless `partialReports` is set.
- **A module that uses `import.meta.glob` could not be parsed.**
- **A type test whose program `tc` cannot vouch for** (see [Type tests](#type-tests-test-dts)).
- The file is quarantined or excluded by `testcache.json`.

`tc explain` prints the reason. When V8 coverage is unavailable but the hooks did load, `tc` still caches, using Vite's static import graph as the dependency list, and marks the entry `[fallback: static import graph]`.

### When `tc` itself fails

A test run must never break because of `tc`. If `tc` panics, the panic is recovered, logged as `internal_error` and the run continues as plain Vitest with the same arguments (`vitest run ...`), so the exit code is Vitest's. If Vitest had already finished when the panic happened, its exit code is kept and nothing runs twice. `tc verify` is the exception: it fails.

A failure of `tc` before Vitest starts (cache or lock directory not writable, disk full, unreadable or invalid `testcache.json`) prints one warning and runs plain Vitest; `tc verify` exits `1`. A run log that cannot be written is a warning, never a failure.

### Stopping `tc`

Vitest runs in its own process group. On `SIGINT` or `SIGTERM`, `tc` sends `SIGTERM` to the whole group, `SIGKILL` one second later, stores nothing and exits `130`. If `tc` itself dies without a chance to do that (`SIGKILL`, a crash), the Vitest main process notices within 250 ms that its parent is gone and kills its own group. Passthrough commands (`--watch`, `--ui`, ...) stay in `tc`'s foreground process group so they keep the terminal.

---

## Run log and anomalies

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
| `invoked_by` | `direct`, `script-shell`, `node-preload` or `claude-hook`, read from `TC_INVOKED_BY`, which the [integrations](#integrations) set. |
| `repo_root`, `repo_id` | The repository and its cache directory name. |
| `files` | `discovered`: test files selected. `cached`: replayed. `run`: executed. `uncacheable`: passed but not stored (see [When a pass is not cached](#when-a-pass-is-not-cached)). `quarantined`: executed because they are quarantined. |
| `phases_ms` | Milliseconds per phase. `lock_wait` is the time queued behind another `tc`. |
| `duration_ms`, `saved_s` | Total wall time, and the wall time the cached files saved: each file's share of the run that stored it, so files that ran in parallel are not counted twice. |
| `vitest_exit`, `tc_exit` | Exit codes; `vitest_exit` is `null` when Vitest did not run. |
| `anomalies` | List of `{"code","detail"}`, empty for a normal run. |
| `error` | Present only when `tc` itself failed. |
| `env` | Where the run happened: `os`, `arch`, `ci` (the `CI` variable is set), and once the project is inspected `node`, `vitest`, `package_manager` (from `npm_config_user_agent`, else the lockfile) and `config_file` (relative to the repository). Compare them across runs to see what a repository that fails has in common. |
| `events` | The structured log of the run, oldest first; see [Events](#events). Always a list. |
| `events_dropped` | Present when events were not kept (more than 64 distinct ones, or a line over 32 KiB): how many. |

### Anomaly codes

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

### Events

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

### `tc log`

```text
$ tc log --repo . -n 3
ID        TIME (UTC)                REPO  VIA           MODE   CACHED/RUN/ALL  DURATION  EXIT  SAVED  ANOMALIES
9f86d081  2026-11-20T15:04:05.120Z  app   script-shell  cache  40/2/42         1.9s      0     63.2s  -
1b4e28ba  2026-11-20T15:09:41.004Z  app   claude-hook   cache  42/0/42         14ms      0     65.0s  -
e3b0c442  2026-11-20T15:20:02.377Z  app   direct        cache  41/1/42         6.3s      1     64.1s  stale_entry
```

`tc log --run e3b0` shows that run in full: command, exit codes, file counts, phases, `env`, anomalies and every event. `tc log --anomalies --json | jq .` gives the full records.

### Alerts (`alertCommand`)

When a run ends with any anomaly other than `interrupted` and `alertCommand` is configured, `tc` runs it through `/bin/sh -c` with the JSON line on stdin (the helper process receives it on its stdin too, never on its command line). `tc` has no network code: the command decides where the alert goes.

```json
{ "alertCommand": "curl -fsS -m 8 -d @- https://ntfy.example/tc-alerts" }
```

The command runs in a detached helper process, so it can neither delay nor fail the test run. It is killed after 10 s. If it fails or times out, the next `tc` run prints the reason once on stderr (`tc: warning: the alertCommand of an earlier run failed: ...`) and records it as an `alert_failed` event.

---

## Integrations

None of these change a repository. The script shell and the Node preload are enabled by the installer (see [Install](#install)) and reverted by the uninstaller. The Claude Code hook is not installed by default and is rarely needed now that the preload covers the same commands whatever they look like; add it to `~/.claude/settings.json` yourself if you want it (see below).

### Script shell for npm and pnpm (`tc-shell`)

npm and pnpm run every package script as `<script-shell> -c "<command>"`. With `tc-shell` as the script shell, a script that is exactly one Vitest single run is served by `tc vitest` (logged with `invoked_by: script-shell`); for anything else `tc-shell` replaces itself with `/bin/sh` and the untouched arguments, so stdio, environment, working directory, signals and exit code are the real shell's. A pass-through costs a few milliseconds.

| Rewritten | Passed to `/bin/sh` unchanged |
| --- | --- |
| `vitest run [args]`, `vitest --run [args]` | `vitest`, `vitest watch`/`dev`, `--watch`, `-w`, `--ui`, `vitest bench`/`list`/`related`/`typecheck` |
| the same after `NAME=value` assignments or `cross-env NAME=value` | compound commands: `&&`, `\|\|`, `;`, pipes, `&`, redirections |
| the same through `npx`, `pnpm exec`, `pnpm`, `yarn` or `./node_modules/.bin/vitest` | anything the shell must expand: `$VAR`, globs, `~`, backticks, `$(...)` |
| | every script when `TC_DISABLE` is set, or when the `vitest` on `PATH` is not the one `tc` resolves for the project |
| | `pnpm vitest` / `yarn vitest` when the nearest `package.json` has a script named `vitest` (or cannot be read): the package manager runs that script, not the binary |

`npm run vitest` and `pnpm run vitest` are never rewritten. A command that would watch on a terminal is never taken over, also when the subcommand follows flags (`vitest --run dev`).

`pretest`/`posttest` and all other scripts keep working: they go through the same shim and fall in the right-hand column.

| Package manager | How it is configured |
| --- | --- |
| npm, pnpm 9 and 10 | `script-shell` in `~/.npmrc` (`npm config set script-shell ~/.local/bin/tc-shell`) or `npm_config_script_shell` |
| pnpm 11+ | `pnpm_config_script_shell` in the environment, or `scriptShell` in `pnpm-workspace.yaml`. pnpm 11 ignores `~/.npmrc`, `npm_config_script_shell` and the key in its global `config.yaml` |

`pnpm test -- <file>`: pnpm 10 and later keep the `--` in the command (`vitest run -- <file>`) and Vitest ignores everything after it, so all files run, with or without `tc`. Use `pnpm test <file>`.

### Node preload

A package script is only one way to start Vitest. Agents and people also type `pnpm -s vitest run`, `pnpm exec vitest run src/x`, `timeout 300 npx vitest run ...` or `pnpm lint && pnpm vitest run`, none of which goes through the script shell. The preload does not look at commands at all: `NODE_OPTIONS=--require <prefix>/lib/testcache/node-preload.cjs` loads one small file into every Node process of the shell, and when that process is the Vitest CLI it replaces itself with `tc vitest <same arguments>` (`execve`, so the pid, the terminal, signals and the exit code are tc's; on a Node without `process.execve` it starts tc and exits with its status). The run is logged with `invoked_by: node-preload`. The preload tells `tc` which Vitest was launched in `TC_VITEST_ENTRY`, which never reaches Vitest or the tests. When that is not the project's Vitest, or the project has none (also none below the repository root, but one above it), `tc` runs the launched one uncached.

It steps aside, leaving plain Vitest, when:

- `TC_DISABLE` is set (which `tc` does for the Vitest it starts, so nothing loops);
- the process is not the Vitest CLI entry (`.../vitest/vitest.mjs`, also reached through `node_modules/.bin/vitest`), or it is a worker thread;
- `node` was given flags of its own (`node --inspect node_modules/.bin/vitest`): they would be lost;
- a script sets its own `NODE_OPTIONS` without keeping the inherited value.

Watch mode, `--ui`, `--coverage` and the other [passthrough commands](#limits) reach `tc`, which hands them straight back to Vitest.

**When it cannot reach `tc`** (binary missing, not executable, or not a native Mach-O/ELF program of a plausible size) the tests still run on plain Vitest and the failure is never silent: one line on stderr (`tc: node preload: ...; running plain Vitest`) and one line in `<cache root>/preload-errors.log` (mode 0600) with the time, pid, directory and reason (rotated at 256 KiB). `tc doctor` shows the count and the latest entries. These checks happen before `execve` because a failed `execve` cannot be caught: Node aborts. A real binary that is truncated or built for another CPU would still fail that way; reinstall.

Every other Node process pays for loading the file and nothing else (measured: 42.0 ms vs 42.2 ms for `node -e 0`). It only applies to shells that load the block (zsh through `~/.zshenv`, interactive bash through `~/.bashrc`); a tool that starts Node with a clean environment is not covered.

### Claude Code hook (`tc claude-hook`)

A `PreToolUse` hook for the Bash tool. It reads the hook JSON on stdin and, for commands that run Vitest once directly (`npx vitest run ...`, `pnpm exec vitest run ...`, `pnpm vitest run ...`, `yarn vitest run ...`, `./node_modules/.bin/vitest run ...`, `vitest run ...`, also after `cd <dir> &&`), answers with the [documented response](https://code.claude.com/docs/en/hooks#pretooluse-decision-control) that replaces the command:

```json
{"hookSpecificOutput":{"hookEventName":"PreToolUse","updatedInput":{"command":"cd app && TC_INVOKED_BY=claude-hook ~/.local/bin/tc vitest run tests/a.test.ts","description":"...","timeout":120000}}}
```

For anything else it prints nothing, which leaves the tool call untouched. Details:

- Only the launcher is replaced. Arguments, pipes, redirections and neighbouring commands stay byte for byte: `npx vitest run 2>&1 | tail -20` becomes `TC_INVOKED_BY=claude-hook ~/.local/bin/tc vitest run 2>&1 | tail -20`. The path is the hook's own binary, written with `~/` when it is under your home directory and needs no quoting, otherwise absolute and quoted.
- `updatedInput` carries every other field of the tool input unchanged, as the hook contract requires. The hook sets no `permissionDecision`: the rewritten command goes through the normal permission flow.
- It only rewrites when the directory the command runs in (the session `cwd`, followed through literal `cd <dir>` steps) resolves a Vitest binary. `pnpm vitest` and `yarn vitest` are left alone when a package script is named `vitest`, as in the script shell. Commands using subshells, `$(...)`, backticks, heredocs or comments are left alone.
- The rewrite is idempotent and tolerates rtk prefixes: `rtk proxy npx vitest run a` becomes `TC_INVOKED_BY=claude-hook rtk proxy ~/.local/bin/tc vitest run a`, `rtk vitest a` becomes `TC_INVOKED_BY=claude-hook ~/.local/bin/tc vitest a`, and a command already rewritten (also the `tc vitest` form) is not touched.
- Claude Code runs matching hooks in parallel on the original command. With rtk's hook installed, both rewrite a direct Vitest command, so exclude Vitest in rtk (`[hooks] exclude_commands = ["vitest"]` in its `config.toml`).

Settings snippet (`~/.claude/settings.json`):

```json
{
  "hooks": {
    "PreToolUse": [
      { "matcher": "Bash", "hooks": [{ "type": "command", "command": "~/.local/bin/tc claude-hook" }] }
    ]
  }
}
```

### Turning everything off (`TC_DISABLE`)

`TC_DISABLE=1` (any value except empty and `0`) disables every path: the script shell passes everything to `/bin/sh`, the Node preload does nothing, the hook prints nothing, and `tc vitest` runs plain Vitest (logged with `mode: disabled`). It adds `run` only when Vitest would not watch and no `run` or `--run` is given. `tc` sets it for the Vitest process it starts, so a test that itself runs a package script gets plain Vitest instead of queueing behind the run that started it.

### Worktrees share one cache

Keys are built from repo-relative paths and content hashes, never from where a checkout lives, so every checkout of a repository reads and writes the same cache. A new `git worktree` starts with everything its repository already has: the first run there replays whatever is unchanged, and so does `tc explain`, without starting Node. What makes that work:

- the repo id comes from the shared git directory (read from `.git` and `commondir`, no `git` process);
- the node_modules install marker is hashed by what it describes: pnpm's `.modules.yaml` (JSON since pnpm 11) with its keys sorted and `prunedAt` removed, because each worktree has its own install of the same lockfile;
- the records of the main-process inputs and of test discovery use repo-relative paths;
- a test keeps up to 8 dependency lists (`deps/<baseKey>.json`, newest first). Two checkouts, or two branches, whose sources make one test execute different files each find their own entries; with a single list they would evict each other on every run. An entry found through an older list is as valid as any: it says that with those inputs at those contents the test passed.

What stays per checkout: the limit on concurrent Vitest runs (`maxConcurrentRuns`), so two worktrees do not queue behind each other. `tc clean`, `tc stats`, `tc gc` and the quarantine list act on the whole repository. A test that reads a variable holding an absolute path (`PWD`, `INIT_CWD`) depends on its value and is not shared.

---

## Guarantees

- **Only passes are cached**: failing test runs never write a cache entry and always re-run (`--no-cache` neither reads nor writes cache entries).
- **A pass is stored only under content the test saw**: see [When a pass is not cached](#when-a-pass-is-not-cached).
- **The worker hooks are transparent**: the functions `tc` replaces to record what a test reads, spawns or connects to (`node:fs`, `node:fs/promises`, `node:child_process`, `node:net`, `node:dgram`, `node:dns`) keep the name, length, prototype and own properties of the originals, including `util.promisify.custom`, so `promisify(execFile)`, `promisify(exec)`, `promisify(fs.exists)` and `promisify(dns.lookup)` resolve to the same shapes as without `tc`. `structuredClone`, `os.homedir` and, in the main process, `fetch`/`http` are wrapped too. When the config names an `environment`, `runner` or `snapshotEnvironment` file of its own, or sets `sequence.setupFiles: 'parallel'`, workers get one extra `--require <runtime>/tc-preload.cjs`, visible in `process.execArgv`. `tc`'s hooks do not count against `hookTimeout`.
- **Unreadable or corrupt cache data is always a miss**: truncated or unparsable files are treated as misses and removed. A file that cannot be read (no descriptors left, permission denied, I/O error) is also a miss but is never deleted. Entries, dependency records and explain records of older formats are swept once, in every repository of the cache root, the first time a new format runs; the quarantine list is never swept.
- **Atomic writes and crash safety**: cache files are written through a same-directory temp file and an atomic `rename`, deliberately without `fsync` (a file lost or cut short by a power failure reads as a miss). Cross-process deduplication (`locks/key-<baseKey>.lock`) and the per-checkout run semaphore (`locks/vitest-*.lock`) use kernel `flock`, so `SIGKILL` leaves no stale lock. Locks only spare duplicate work: one that cannot be created or taken is skipped with a warning, and a run holds at most a quarter of its file descriptor limit (512 at most). A cache directory that cannot be written makes the run plain Vitest, with a warning.
- **Privacy**: cache directories are 0700 and files 0600; directories and files an earlier version created are narrowed when opened. A `TESTCACHE_DIR` that holds other things keeps its own mode (the directories `tc` creates in it are still private). Environment variable values are never written to disk: explain records keep a keyed hash (HMAC-SHA256, random key in `<cache root>/env.key`), so `tc explain` names the variable that changed without its values. Captured test output is stored as printed: a test that logs a secret puts it in its entry.

---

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

---

## Limits

- **Non-deterministic or stateful tests must be excluded**: tests relying on `Date.now()`, `Math.random()`, wall-clock timing or state outside the repository will replay cached passes until a tracked input changes. Exclude them in `testcache.json` `exclude` or run with `--no-cache`.
- **Imported but unused modules are not dependencies.** A module counts when one of its functions ran or one of its exports was read (Vite turns exports into getters, so constants count), or when it was imported with a bare `import './x'` or loaded by a discarded `import('./x')` or `require('./x')` statement. A module imported with bindings that nothing uses is ignored on purpose (this is what keeps barrel files from invalidating everything); if such a module is later edited to do something at its top level, tests that load it keep their cached pass until another input changes. So is a side effect behind a non-literal specifier (`import(name)`).
- **Global `setupFiles` and the config affect every test**: editing a setup file, a `globalSetup` file, a file the config imports, a `.env` file, a lockfile or any other project file re-runs all tests.
- **A file that has to run costs more than under plain Vitest**: it runs with V8 precise coverage (`Profiler.startPreciseCoverage`), which is how `tc` learns what it depends on. On a 1,248-file suite a run with an empty cache took 8% longer than plain Vitest. On smaller suites it took 8% to 20% longer: the cost is per test file, so suites of many quick files feel it most. While coverage is on, V8 does not inline a function into its callers until it has been reported, so a test that spends its time in tight loops of small functions (a parser, numeric code) can run two to three times slower when it is measured, and a test already close to its timeout can exceed it on a loaded machine. The first run of a project also runs Vitest file discovery and learns the main-process inputs.
- **Environment variables that appear later are not seen through `loadEnv` or enumeration**: a key is tracked once the config has read it, so a variable that did not exist when the config read `env.SOME_KEY` (and got `undefined`), or when it ran `Object.keys(process.env)`, does not invalidate when it is set later. `VITE_*` is always in the key; list any other such variable in `testcache.json` `env`.
- **Whole-environment reads other than `loadEnv` put every variable in the key**: `{ ...process.env }` or `dotenv` in the config, `test.env: loadEnv(...)`, a `.env` file that uses `$VAR` expansion, a CommonJS config, or a Node without `module.registerHooks`. Results are then correct but only reused while the environment is identical, which in practice means the same shell session.
- **Locale without `LANG`/`LC_ALL`**: when neither is set, Node takes the locale from the operating system settings (on macOS, the user's language preferences), which `tc` does not read.
- **Shim defaults outside the project tree**: a global default changed with `volta install node@x`, `asdf global` or `mise use -g` is only seen when it lives in a pin file in an ancestor of the project (for example `~/.tool-versions` for a project under `$HOME`). Otherwise the next real run notices the mismatch and refuses to cache until the version is resolved again.
- **Untracked scopes**: reads outside the repository root (e.g. `/tmp`) and inside `node_modules` (beyond lockfiles, the install marker and the Vitest version) are not tracked. A config dependency outside the repository is tracked; a test's own reads outside it are not. A test that *runs code* outside it is never cached, and `tc explain` names the module: the repository root is the nearest directory with a `.git`, so in a monorepo copied without one (a source archive, a Docker build context) the package itself is the root and its sibling packages are outside. Run `git init` at the top of the copy to have them tracked.
- **Glob contents during a run**: `import.meta.glob` listings are compared before and after the run, but files matched by a glob with a `query` are not checked against the two-second rule. On a test's first run its globs are not known beforehand, so a file added to a glob directory during that run is not detected.
- **A directory swapped during a first run**: renaming a directory of dependencies into place keeps the old change times of the files inside. On a first run of a test, with nothing known about its inputs beforehand, this is not detected.
- **`tc` killed by `SIGKILL` while queued or running**: nothing is cached and locks are released by the kernel; Vitest stops through its parent watchdog (see above). A test that itself detaches a child into another process group can leave that child behind.
- **Arguments after a bare `--`** are dropped, as Vitest itself ignores them.
- **Never cached** (plain Vitest runs): watch mode; the subcommands `watch`, `dev`, `bench`, `list`, `typecheck`, `init`, `doctor`, `complete`; `--watch`/`-w`, `--ui`, `--open`, `--api*`, `--update`/`-u`, `--coverage` and every `--coverage.*` (only `--coverage=false` and `--coverage.enabled=false` are cached), `--typecheck*`, `--browser*`, `--inspect*`, `--diff <path>`, `--workspace`, `--standalone`, `--mergeReports`, `--clearCache`, `--listTags`, `--experimental.*` other than `fsModuleCache=false`, `--lastFailed`, `--sinceLastRun`, `--fsModuleCache`, `--detectAsyncLeaks`, `--no-isolate`/`--isolate=false`, `--help`, `--version`; `file:line` filters; `related` and `--changed` without `--run`; `--config` naming no file under the root.
- **`vitest related <sources> --run`** (what lint-staged and commit hooks run) is cached. A cached file is replayed when a source is the test, a file its passing run executed, or a file under one of its `import.meta.glob` directories; `package.json` and `vite.config.*`/`vitest.config.*` select every test, as Vitest's default `forceRerunTriggers` do. The files without a cached pass go to Vitest with the sources, and Vitest picks the ones that import a source. Two differences from plain Vitest, neither of which changes a result: a cached test that only imports a source without executing it is not listed, and custom `forceRerunTriggers` are not read, so a trigger of your own reruns only the uncached tests. When none of those is related, Vitest prints `No test files found` with the files it was given before `tc` lists the cached ones.
- **Vitest projects** (`test.projects`, and on Vitest 3 `test.workspace` or a `vitest.workspace.*` file) are cached per (project, file). `--project <name>` (repeatable, with Vitest's glob and `!` negation) selects the pairs plain Vitest selects and is served from the cache. A project tc cannot represent (no unique name, browser mode, a vm pool, `isolate: false`, `sequence.shuffle`, or a config tc could not read) runs uncached with its own reason in `tc explain`; the rest of the run is cached. Browser mode itself is never cached.
- **Custom pools run uncached**: a pool that is not one of Vitest's own (a plugin that runs the tests in an edge or worker runtime, for example) runs its files without tc's hooks, exactly as without `tc`. `tc explain` gives the reason.
- **Type tests are keyed on the whole program** unless `typecheck.ignoreSourceErrors` is set: any change to a file `tsc` checks runs them again (see [Type tests](#type-tests-test-dts)).
- **Vitest's transform cache is off under `tc`**: on Vitest 5 a file that does have to run pays the full transform again instead of reading `node_modules/.vitest-cache`.
- **Supported Vitest versions**: the whole end-to-end suite runs against 3.2.7 (`testdata/fixture-vitest3`), 4.1.11 (`testdata/fixture-vitest`) and 5.1.1 (`testdata/fixture-vitest5`); select one with `TC_TEST_FIXTURE=<dir> go test ./...`. Other majors are not tested; 3.0.6 was tested by hand.
- **A CI known only by provider variables** (without `CI`) is treated as none: with a terminal on stdin and no `run`, the run is not cached (see watch mode under [Arguments](#arguments)).
- **Include patterns built from something `tc` does not track** (a config that builds them from a directory listing) are only read again when a tracked input changes.
- **Above the repository root**: a config found there is hashed, but tsconfig files and lockfiles there are not.
- **Line numbers and source text are not part of the key when `normalizeHash` is on.** Adding or removing a comment, a blank line or a top-level type changes the line numbers in stack traces and what `Function.prototype.toString()` returns, but not the cache key. A test that asserts either one (a `file.ts:12:` match, an inline snapshot of a function's source or of an error) can be replayed while it would now fail. Set `"normalizeHash": false` for such a project.
- **The git blob table trusts `git status` for plain repositories.** `/etc/gitattributes` is not read. A git built without sub-second timestamps does not notice a same-size edit made within the same second as the checkout with its mtime restored.
- **Printing the whole environment**: `util.inspect(process.env)` and `console.log(process.env)` bypass the environment proxy, so the values they print are not inputs.
- **File times and sizes**: the modification times and sizes `stat` returns are not inputs (size only through content).
- **Untracked symlinks that only imports go through** (Vite names modules by their real path) are not seen; git-tracked ones are. Workspace links in `node_modules` are covered by the install marker.
- **A plugin that reads a file once and reuses it** for several modules makes it an input of the first module only.
- **Reads in the main process**: a read by project code made through a library after an `await` may lose the project frame and be taken for the library's own. Reads by Vite, Vitest, Rollup, Rolldown and esbuild outside a module are ignored on purpose.
- **Native code**: what a native addon or a SQLite database opens on its own is not seen (the addon or database file is an input).
- **Vitest 3 with a `runner` of your own**, and `sequence.hooks` `list` or `parallel` or a Vitest older than 3.2: every loaded module of a test file counts as executed.
- **Vitest projects and type tests on Vitest 3.0** run uncached: projects need the `configureVitest` hook of 3.1.
- **A custom environment from an installed package**: what it reads before tc's setup file is only seen when project code is on the stack.
- **Different `tc` versions sharing one cache root**: an older one still deletes and rewrites what it does not understand. The quarantine list is kept under a file name it does not erase.
- **`env.key`**: a cache root copied without it (or with another one) only changes what `explain` says about variables; keys and hits do not depend on it. It sits next to the records, so whoever can read the whole cache root (a CI cache artifact included) can test guesses of low-entropy values.
- **POSIX only**: process groups, signals and `flock` are used directly.

---

## Configuration

`tc` loads and merges JSON config files in order (later files override scalar settings and append to `exclude`/`env`):

1. `~/.config/testcache/config.json` and `~/.config/testcache/testcache.json` (or `$TESTCACHE_CONFIG_DIR`)
2. `<repo-root>/testcache.json`
3. `<project-root>/testcache.json` (when running in a monorepo subdirectory)

| Key | Type | Default | Description |
| --- | --- | --- | --- |
| `exclude` | `string[]` | `[]` | Glob patterns (`*`, `?`, `[...]`, `{a,b}`, `**`) relative to the project root for test files that always run uncached. A malformed pattern is an error. |
| `env` | `string[]` | `[]` | Additional environment variable names included in `baseKey`. |
| `maxConcurrentRuns` | `int` | `1` | Maximum concurrent Vitest invocations per checkout (each `git worktree` counts on its own). |
| `maxWorkers` | `int` | unset | Cap passed to Vitest as `--maxWorkers` unless the flag is given on the CLI. Unset, the number of workers is left to Vitest and to the project's own config, so a run that misses the cache is not slower than plain Vitest. Set it to share a machine between several runs. Not part of the cache key. |
| `maxCacheBytes` | `int64` | `1073741824` (1 GiB) | Per-repository cache size limit before LRU eviction. |
| `maxAgeDays` | `int` | `30` | Maximum age in days before unused cache files expire. |
| `normalizeHash` | `bool` | `true` | Strip non-meaningful comments, normalize multi-line whitespace and drop top-level type-only TypeScript statements when hashing executed JS/TS/JSX/CSS modules and test files (files a test reads are always hashed byte for byte); set `false` for raw byte hashing. |
| `revalidateRate` | `float64` | `0.02` | Probability (`0.0`–`1.0`) that each cache hit is re-run on `tc vitest` to detect flaky tests or untracked inputs. |
| `alertCommand` | `string` | `""` | Shell command run with the run-log line on stdin when a run has anomalies (see [Alerts](#alerts-alertcommand)). Any config file may set it; the user config is the usual place. |
| `trackJson` | `string[]` | `[]` | JSON files a test depends on key by key instead of as a whole (see [Large JSON files](#large-json-files-trackjson)). Paths are relative to the config file that lists them; `*` matches inside one directory, and `{a,b}` works too. |
| `partialReports` | `bool` | `false` | Keep caching runs whose report a machine reads; the report then lists only the files that ran (see [Reports](#reports)). |

Unknown keys are ignored with a warning that names the closest known key (keys starting with `$` are not reported). A UTF-8 byte order mark is accepted. `maxAgeDays` is capped at 100000, and sizes saturate instead of overflowing.

Changing `maxCacheBytes`, `maxAgeDays`, `revalidateRate`, or `alertCommand` does not invalidate existing test cache keys.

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

---

## Cache Location & Bounds

- **Cache root**: `~/.cache/testcache/` (overridable via `TESTCACHE_DIR`). A relative `TESTCACHE_DIR` or `TESTCACHE_CONFIG_DIR` is made absolute against the directory `tc` was started in.
- **Repository identity**: the git directory shared by a checkout and its worktrees, or the checkout path outside git. `TESTCACHE_REPO_ID` replaces it with a name of your choice, so clones at different paths share one cache (keys use repo-relative paths and content, so this is safe).
- **Per-repo directory**: `~/.cache/testcache/<repo-id>/`, where `<repo-id>` is the first 16 bytes (32 hex chars) of SHA-256 of the repository's git directory: the one the main checkout and every `git worktree` of it share. Outside git it is the checkout path. See [Worktrees](#worktrees-share-one-cache).
- **Layout**:
  - `entries/`, `deps/`, `discovery/`, `meta/`: cached outputs, dependency lists, discovery snapshots, `explain` metadata, and the main-process input records (`meta/config-*.json`).
  - `filehashes.json`, `stats.json`, `quarantined.json`, `gc.stamp`: per-repo file hash cache, cumulative stats, quarantined test list (a `quarantine.json` of an earlier version is still read and merged), and last-GC timestamp.
  - `locks/`, `runtime/`: `flock` lock files (`locks/active.lock` is held by runs and keeps `tc clean` away), materialized runner scripts, and ephemeral `run-*` directories.
  - `<cache-root>/env.key` and `format-version`: the key of the environment value hashes, and the format the cache root was last swept for.
  - `<cache-root>/node-versions.json`: shared `node --version` lookup cache (binary identity, plus version pins for shims).
  - `<cache-root>/preload-errors.log` (+ `.1`): runs the [Node preload](#node-preload) could not hand to `tc`.
  - `<cache-root>/runs.jsonl` (+ `.1`, `.2`), `runs.lock`, `alert-error.log`: the [run log](#run-log-and-anomalies), its append lock and the last `alertCommand` failure. `tc clean --all` removes them with everything else.
- **Bounds & eviction**: bounded per repository by `maxCacheBytes` (default `1 GiB`) and `maxAgeDays` (default `30` days). Cache hits update entry/dep mtimes in place (throttled to 1 minute) for accurate LRU eviction. `tc` runs non-blocking opportunistic GC at most once every 24 hours after an actual test run; `tc gc` runs blocking GC immediately and removes orphaned temp/run files and unused key and discovery lock files older than 1 hour. Both also delete the cache directory of any other repository unused for `maxAgeDays`, so the cache of a deleted or moved checkout does not stay behind forever.

## License

Licensed under the [Apache License, Version 2.0](LICENSE). See [NOTICE](NOTICE).
