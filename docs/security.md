# Security

`tc` is not a sandbox. Running tests runs the repository's code with your permissions, with or without `tc`. That code can write anywhere you can, the cache included.

## What a cloned repository can and cannot do

A `testcache.json` inside a checkout arrives with a clone, so it is not trusted with anything that reaches the machine beyond what running the tests already does.

It can change how its own tests are cached: `exclude`, `env`, `normalizeHash`, `revalidateRate`, `partialReports`, the bounds of its own cache, and concurrency.

It cannot:

- set `alertCommand`, which runs a shell command: it is ignored with a warning;
- point `trackJson` outside the repository: matches whose real path is outside are ignored with a warning;
- expire other repositories' caches: only the user config's `maxAgeDays` does that;
- take another repository's cache with a crafted `.git`: the identity is confirmed by git's back reference (`worktrees/<n>/gitdir`, or a submodule's `core.worktree`), and a `.git` file git does not confirm gets the checkout path as identity;
- start a program through tc's own git calls: they turn off fsmonitor, hooks and content filters from the repository's config, and allow no transport.

## Secrets in the cache

- **Test output is stored as printed.** A test that logs a secret puts it in its entry.
- **Environment variable values are not written to disk by tc.** Explain records keep a keyed hash (HMAC-SHA256, random key in `<cache root>/env.key`), so `tc explain` names the variable that changed without its values. The key sits next to the records: whoever can read the whole cache root can test guesses of low-entropy values.
- **The run log masks secret-looking arguments** in `argv`, by name. A secret passed as a bare word is not recognised. Spawned programs are recorded without their arguments.
- **File modes**: cache directories are 0700 and files 0600. Directories and files an earlier version created are narrowed when opened. A `TESTCACHE_DIR` that holds other things keeps its own mode (the directories `tc` creates in it are still private).

## Network

`tc` has no network code. An `alertCommand` you configure decides where an alert goes. The installer script downloads releases from GitHub.

## CI cache trust

A cached entry is taken as proof that a test passed. **Whoever can write the CI cache can forge a pass.** Restrict who can write it, and run without the cache (`--no-cache`, or a clean cache) where a result must not depend on that trust.

On GitHub Actions, a cache saved by a pull request is visible to that pull request only, so it cannot put results into another one's. Workflows that run for the base branch write the cache every new pull request starts from. See [CI](ci.md).

## Releases

`get.sh` checks the archive against the release's `checksums.txt`. Release artifacts also carry a build provenance attestation:

```sh
gh attestation verify <archive> --repo chsotelo/testcache
```
