# CI

Install the binary only, and keep the cache directory between jobs with your CI's cache. The installer changes no shell file in this mode.

## GitHub Actions

```yaml
- uses: actions/setup-node@v4
  with:
    node-version: 22.12.0   # an exact version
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
- run: ~/.local/bin/tc report --markdown >> "$GITHUB_STEP_SUMMARY"
  if: always()
```

- **Pin an exact Node version.** The Node version is part of every key. A runner whose Node patch version changes loses the cache.
- **Pin a release** with `TESTCACHE_VERSION`, and update the pin on purpose.
- `tc report` summarizes the run log, which travels in the cached directory, so it covers earlier jobs too. Add `--since 1h` to narrow it. See [run log](run-log.md#tc-report).

## What travels in the cache

The cached directory holds more than results:

- **Test output.** Entries store what tests printed. A test that logs a secret puts it in the cache.
- **`env.key`**, the key of the environment value hashes. Whoever can read the whole directory can test guesses of low-entropy values.
- **The run log** (`runs.jsonl`), with paths and command lines.

**Whoever can write the CI cache can forge a pass.** Treat write access to the cache like write access to the test results. See [security](security.md#ci-cache-trust).

## Which runs share a cache

Each job restores the newest cache and saves its own under a new key. A fresh clone, a fresh `node_modules` and a new runner do not matter: keys are built from content and repo-relative paths, and the Node binary is identified by its version. `CI=true` is part of every key, so CI and local runs keep separate entries.

The repository is identified by where its checkout lives. That is the same from one job to the next on GitHub-hosted runners, GitLab CI and CircleCI. A pool of self-hosted runners usually clones into a different directory per runner: set `TESTCACHE_REPO_ID` (for example to `${{ github.repository }}`) so every clone uses the same cache, and give `actions/cache` a `path` that is the same on every runner, since its cache version depends on it.

On GitHub Actions a cache saved by a pull request is visible to later runs of that pull request only. A new pull request sees the caches of its base branch. If the workflow runs on pull requests only, every first run of a pull request is cold. Run it on pushes to the base branch too (`on: push: branches: [main]`). That run is incremental, since it starts from the previous push's cache, and it stores the cache every new pull request starts from.

## Only the tests a change affects

A workflow that runs `vitest run --changed <base>` can run `tc vitest run --changed <base>` instead. tc lists the changed files the way Vitest's git provider does (changed since the merge base with `<base>`, staged, modified and untracked) and takes the `related` path: the affected files with a cached pass are replayed, and the others go to Vitest, which picks the affected ones among them. A cold run therefore runs what `--changed` runs. On a later push of the same pull request, with the previous cache restored, an affected file runs only if its inputs changed since its cached pass. Plain `--changed <base>` reruns everything affected since the base.

The run goes to Vitest uncached with test filters, without `run` or `--run`, with an empty `--changed=` or a `true`/`false`/`yes`/`no` value, and when git fails (no repository, unknown commit), so Vitest reports it. A custom `vcsProvider` (Vitest 4 and later) is not consulted: tc asks git. See also the [limits of `related`](limits.md#vitest-related).

## Shards

`tc vitest run --shard=<index>/<count>` gives each shard the files Vitest's default sequencer would give it: the files sorted by the SHA-1 of their path (from the root config's root, also with projects and whatever the cache holds; `--project` is applied before the split), cut into `count` ranges (Vitest 3 and Vitest 4+ cut them differently, and tc follows the installed version).

- Each shard replays its own cached files and hands only its own uncached ones to Vitest, as a file list without `--shard`.
- The split depends on the file list alone, never on what a shard has cached, so the shards cover every file exactly once even when their caches differ.
- `--shard` is not part of any key: a result stored by one shard serves another one, a run without shards and a local run alike.
- With more shards than files tc hands the run to Vitest unchanged, which reports the error.
- A config with its own sequencer (`sequence.sequencer`) gets the default split: every file is still covered exactly once, but a shard may hold other files than that sequencer would give it.

Keep one cache per shard:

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
