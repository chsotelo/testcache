# Install

Requirements: macOS or Linux (x64 or arm64), zsh or bash, Node, and a project using Vitest 3, 4 or 5. Building from source needs Go 1.26+.

## From a release

```sh
# install the binary only; it prints how to activate
curl -fsSL https://raw.githubusercontent.com/chsotelo/testcache/main/scripts/get.sh | sh
# install and activate machine-wide
curl -fsSL https://raw.githubusercontent.com/chsotelo/testcache/main/scripts/get.sh | sh -s -- --global
```

`get.sh` downloads the release archive for your system from GitHub Releases, checks it against the release's `checksums.txt`, and runs the `scripts/install.sh` inside it. Arguments after `sh -s --` go to that installer. `TESTCACHE_VERSION=v1.2.3` in the environment of `sh` picks a release instead of the latest. `PREFIX` changes the install prefix.

Release artifacts carry a build provenance attestation. `get.sh` does not check it. To check an archive yourself:

```sh
gh attestation verify testcache_linux_amd64.tar.gz --repo chsotelo/testcache
```

## From a source checkout

```sh
git clone https://github.com/chsotelo/testcache.git && cd testcache
./scripts/install.sh            # add --global to activate
```

The installer uses the prebuilt `bin/tc` of a release archive. In a source checkout it builds `./cmd/tc` with `-trimpath` and stamps the version from `git describe --always --dirty` (`dev` if `git` is unavailable, or `TC_VERSION` if set). It checks the binary, installs it to `${PREFIX:-$HOME/.local}/bin/tc` plus the link `tc-shell -> tc`, writes the Node preload to `<prefix>/lib/testcache`, and keeps a copy of the uninstaller (and of `rcblock.sh`, shared by both scripts) there.

To build without installing: `go build -trimpath -o tc ./cmd/tc`.

## Installer flags

| Command | What it does |
| --- | --- |
| `install.sh` | Fresh install: puts the binary in place and prints how to activate. Upgrade: keeps the activation you have. |
| `install.sh --global` | Activates tc machine-wide: script shell and Node preload. |
| `install.sh --no-node-preload` | Activates the script shell only. |
| `install.sh --no-integrations` | Installs the binary and changes no shell file and no `.npmrc`. |

Without activation, call `tc` yourself: `~/.local/bin/tc vitest run`.

On Linux, `tc` is also the name of the iproute2 traffic-control tool (`/usr/sbin/tc`). The integrations call testcache's binary by its full path, so they are not affected. When you type `tc` yourself, keep `~/.local/bin` ahead of `/usr/sbin` in `PATH`.

## What activation changes

After `--global`, every Vitest single run in a new shell goes through `tc`, in every repository, with no repository change:

- a package script that is exactly one Vitest single run (`pnpm test`, `npm test`, `pnpm run test`, ... when the script is `vitest run`) is served by the [script shell](#script-shell-for-npm-and-pnpm-tc-shell); every other script runs in `/bin/sh` unchanged;
- any other launch of the Vitest CLI (`pnpm vitest run`, `pnpm exec vitest run`, `npx vitest run`, `yarn vitest run`, `node_modules/.bin/vitest run`, inside `&&` chains, pipes or `timeout`) is handed to `tc` by the [Node preload](#node-preload).

The installer:

- writes a marked block to `~/.zshenv` (or `$ZDOTDIR/.zshenv`). When the login shell is bash, it writes it to `~/.bashrc` too, and to the file a bash login shell reads (`~/.bash_profile`, `~/.bash_login` or `~/.profile`; `~/.profile` is created if none exists). The block puts `<prefix>/bin` on `PATH`, exports `pnpm_config_script_shell` (pnpm 11 reads the script shell only from the environment) and adds `--require <prefix>/lib/testcache/node-preload.cjs` to `NODE_OPTIONS`. Values are quoted. A symlinked rc file (dotfiles) is edited where it points to, keeping its mode. The block is replaced in place on reinstall. `<rc>.tc-backup` is written once, with the file without any tc block, and never overwritten. If a begin marker has no end marker, the installer and the uninstaller stop before changing anything and say how to repair it;
- sets `script-shell` in the user `.npmrc` (npm, pnpm 9/10), unless another script shell is already configured there, which it leaves alone;
- checks the preload in a real Node process before installing it.

Some prefixes cannot be activated:

- a prefix containing `${`, `;`, `#` or a backslash is not written to `.npmrc`;
- a prefix with whitespace or a double quote does not get the Node preload;
- a prefix containing `:` cannot be activated, and one with a newline is refused.

Re-running the installer is idempotent. Open a new shell afterwards and run `tc doctor`. Not being activated machine-wide is reported as ok, with how to activate. Turn tc off for one command or one shell with `TC_DISABLE=1`.

## Uninstall

```sh
~/.local/lib/testcache/uninstall.sh                # deactivate, then remove tc
~/.local/lib/testcache/uninstall.sh --keep-binary  # deactivate only
```

The uninstaller removes the tc block from every shell file and the `.npmrc` entry. The installed copy removes the prefix it lives in, so a custom `PREFIX` needs nothing. `./scripts/uninstall.sh`, the same script run from a checkout or a release archive, takes `PREFIX` (default `~/.local`).

`tc-shell` is replaced by a two-line script that runs `/bin/sh`, so shells opened before the uninstall keep running package scripts. Delete it once they are closed.

The integrations are reverted before the binaries are removed. If `tc-shell` is still referenced somewhere the uninstaller did not write (a line added by hand), it stops and keeps the binaries, because every npm/pnpm script would otherwise fail. The preload file is emptied rather than deleted: a shell opened while tc was active still names it in `NODE_OPTIONS`, and Node refuses to start when a `--require`d file is missing. Delete it once those shells are closed.

## Integrations

None of these change a repository. The script shell and the Node preload are enabled by `--global` and reverted by the uninstaller. The Claude Code hook is never installed for you.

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

Watch mode, `--ui`, `--coverage` and the other [passthrough commands](limits.md#never-cached) reach `tc`, which hands them straight back to Vitest.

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
