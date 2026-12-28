#!/usr/bin/env bash
# Builds and installs tc. Activating it machine-wide is a choice (--global), in two ways:
#   - script shell: every package script that is exactly one Vitest single run (`pnpm test`,
#     `npm test`, `pnpm run test`, ...) is served by tc; every other script runs in /bin/sh
#     unchanged.
#   - Node preload: any other way of starting the Vitest CLI (`pnpm vitest run`,
#     `pnpm exec vitest`, `npx vitest`, node_modules/.bin/vitest, ...) is handed to tc by a
#     small file every Node process of the shell loads through NODE_OPTIONS.
#   ./scripts/install.sh                     install the binary; an existing activation is kept
#   ./scripts/install.sh --global            activate both, machine-wide
#   ./scripts/install.sh --no-node-preload   activate the script shell only
#   ./scripts/install.sh --no-integrations   install the binary, change no rc file
# Check the result at any time with `tc doctor`.
# Activation is idempotent and reverted by ./scripts/uninstall.sh.
# Turn tc off for one command or one shell with TC_DISABLE=1.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
BASE="${PREFIX:-$HOME/.local}"
# The rc files are read from any directory.
case "$BASE" in /*) ;; *) BASE="$PWD/$BASE" ;; esac
INSTALL_DIR="$BASE/bin"
TC_BIN="$INSTALL_DIR/tc"
TC_SHELL="$INSTALL_DIR/tc-shell"
PRELOAD_DIR="$BASE/lib/testcache"
PRELOAD="$PRELOAD_DIR/node-preload.cjs"
ZSHENV="${ZDOTDIR:-$HOME}/.zshenv"
# shellcheck source=scripts/rcblock.sh
. "$SCRIPT_DIR/rcblock.sh"

usage() { echo "usage: $0 [--global | --no-integrations | --no-node-preload]" >&2; exit 2; }

mode=keep
case "${1:-}" in
  "") ;;
  --global) mode=global ;;
  --no-integrations) mode=none ;;
  --no-node-preload) mode=shell ;;
  *) usage ;;
esac
[ "$#" -le 1 ] || usage

# What is active now: the rc files holding a tc block, whether one loads the Node preload, and
# the script shell of the user .npmrc.
detect_activation() {
  local rc target
  blocks=()
  block_preload=0
  for rc in "${ALL_RC[@]}"; do
    target="$(resolve_link "$rc")" || continue
    has_block "$target" || continue
    blocks+=("$rc")
    if block_has_preload "$target"; then block_preload=1; fi
  done
  npmrc="$(user_npmrc)"
  npm_current="$(npmrc_shell "$npmrc")"
  npm_is_tc=0
  case "$npm_current" in tc-shell | */tc-shell) npm_is_tc=1 ;; esac
}
detect_activation

# Without a flag an upgrade keeps what is there: it must not turn anybody off.
write_rc=0
write_npm=0
preload=0
case "$mode" in
  global) write_rc=1; write_npm=1; preload=1 ;;
  shell) write_rc=1; write_npm=1 ;;
  keep)
    if [ "${#blocks[@]}" -gt 0 ]; then
      write_rc=1; write_npm=1; preload=$block_preload
    elif [ "$npm_is_tc" -eq 1 ]; then
      write_npm=1
    fi
    ;;
esac

case "$BASE" in
  *$'\n'*) echo "The install prefix cannot contain a newline. Nothing was installed." >&2; exit 1 ;;
  *:*)
    if [ "$write_rc" -eq 1 ]; then
      echo "PATH cannot carry a ':', so $BASE cannot be activated. Nothing was installed." >&2
      exit 1
    fi
    ;;
esac

rc_files=()
add_rc() {
  local seen
  for seen in ${rc_files[@]+"${rc_files[@]}"}; do
    [ "$seen" != "$1" ] || return 0
  done
  rc_files+=("$1")
}
# The file a bash login shell reads. ~/.profile is the last one it looks for, so creating it
# hides nothing.
bash_login_file() {
  local rc
  for rc in "$HOME/.bash_profile" "$HOME/.bash_login"; do
    if [ -e "$rc" ]; then echo "$rc"; return; fi
  done
  echo "$HOME/.profile"
}
if [ "$write_rc" -eq 1 ]; then
  add_rc "$ZSHENV"
  if [ "$(basename "${SHELL:-}")" = "bash" ]; then
    add_rc "$HOME/.bashrc"
    add_rc "$(bash_login_file)"
  fi
  for rc in ${blocks[@]+"${blocks[@]}"}; do
    add_rc "$rc"
  done
  # Checked before anything is installed, so a damaged rc file leaves the machine as it was.
  for rc in "${rc_files[@]}"; do
    check_rc "$rc" || exit 1
  done
fi

# A release archive ships the binary in bin/tc; a source checkout builds it.
PREBUILT="$REPO_ROOT/bin/tc"

# Build or copy to a temporary path and check it before it replaces anything: a broken
# binary must never become the script shell of every npm/pnpm script.
mkdir -p "$INSTALL_DIR"
tmp_bin="$(mktemp "$INSTALL_DIR/.tc-new.XXXXXX")"
trap 'rm -f "$tmp_bin"' EXIT
if [ -f "$PREBUILT" ]; then
  cp "$PREBUILT" "$tmp_bin"
  chmod 755 "$tmp_bin"
else
  if [ -n "${TC_VERSION:-}" ]; then
    VERSION="$TC_VERSION"
  elif command -v git >/dev/null 2>&1 && VERSION="$(git -C "$REPO_ROOT" describe --always --dirty 2>/dev/null)" && [ -n "$VERSION" ]; then
    :
  else
    VERSION="dev"
  fi
  (cd "$REPO_ROOT" && go build -trimpath -ldflags "-X main.version=${VERSION}" -o "$tmp_bin" ./cmd/tc)
fi
VERSION="$("$tmp_bin" --version)"
VERSION="${VERSION#tc }"
[ "$(TC_DISABLE=1 "$tmp_bin" script-shell -c 'printf ok')" = "ok" ] || { echo "tc script shell self-check failed; nothing installed" >&2; exit 1; }
mv -f "$tmp_bin" "$TC_BIN"
trap - EXIT
ln -sfn tc "$TC_SHELL"
echo "Installed tc ${VERSION} to $TC_BIN"

# The Node preload is always written next to the binary, activated or not: a shell opened
# while it was active keeps naming it in NODE_OPTIONS, and Node refuses to start when a
# --require'd file is missing. It is checked in a real Node process before it replaces the
# installed one, for the same reason.
mkdir -p "$PRELOAD_DIR"
# Kept next to the preload: an install from a downloaded archive has no checkout to run it from.
UNINSTALLER="$PRELOAD_DIR/uninstall.sh"
cp "$SCRIPT_DIR/rcblock.sh" "$PRELOAD_DIR/rcblock.sh.tmp" && chmod 644 "$PRELOAD_DIR/rcblock.sh.tmp" && mv -f "$PRELOAD_DIR/rcblock.sh.tmp" "$PRELOAD_DIR/rcblock.sh"
cp "$SCRIPT_DIR/uninstall.sh" "$UNINSTALLER.tmp" && chmod 755 "$UNINSTALLER.tmp" && mv -f "$UNINSTALLER.tmp" "$UNINSTALLER"
tmp_preload="$(mktemp "$PRELOAD_DIR/.node-preload.XXXXXX")"
trap 'rm -f "$tmp_preload"' EXIT
"$TC_BIN" node-preload > "$tmp_preload"
# An upgrade that cannot check the new preload keeps the one already in use.
keep_old=0
if [ "$mode" = keep ] && [ "$block_preload" -eq 1 ] && [ -f "$PRELOAD" ]; then keep_old=1; fi
if command -v node >/dev/null 2>&1; then
  if [ "$(NODE_OPTIONS='' node --require "$tmp_preload" -e 'process.stdout.write("ok")' 2>/dev/null)" != "ok" ]; then
    echo "The Node preload failed its self-check; it was not installed." >&2
    preload=$keep_old
    rm -f "$tmp_preload"
  fi
elif [ "$keep_old" -eq 1 ]; then
  echo "Note: node is not in PATH, so the new Node preload could not be checked; the installed one stays active."
  rm -f "$tmp_preload"
else
  echo "Note: node is not in PATH, the Node preload could not be checked and is not activated."
  preload=0
fi
if [ -f "$tmp_preload" ]; then
  chmod 644 "$tmp_preload"
  mv -f "$tmp_preload" "$PRELOAD"
fi
trap - EXIT
if [ "$preload" -eq 1 ]; then
  case "$PRELOAD" in
    *[[:space:]]* | *'"'*)
      echo "Refused: NODE_OPTIONS cannot carry whitespace or a double quote, so the Node preload is not activated: $PRELOAD"
      preload=0
      ;;
  esac
fi

in_path=1
case ":${PATH:-}:" in
  *":$INSTALL_DIR:"*) ;;
  *) in_path=0 ;;
esac

# pnpm 11+ reads the script shell only from the environment: a managed block in ~/.zshenv,
# which every zsh (interactive, scripts, editors' terminals) loads. When the login shell is
# bash, the same POSIX block also goes to ~/.bashrc and to the file a login shell reads; its
# guards keep a shell that reads both from adding anything twice.
# The lines of the block are expanded by the shells that load it, not here.
# shellcheck disable=SC2016
write_env_block() {
  local rc="$1" block dir
  dir="$(shell_quote "$INSTALL_DIR")"
  block="$(mktemp)"
  {
    printf '%s\n' "$BLOCK_BEGIN"
    printf '%s\n' "# Serves Vitest runs through tc. Off: TC_DISABLE=1. Check: tc doctor. Remove: $UNINSTALLER"
    # Lets a new shell find tc by name. A no-op when the directory is already in PATH.
    printf '%s\n' "case \":\${PATH:-}:\" in"
    printf '%s\n' "  *:$dir:*) ;;"
    printf '%s\n' "  *) export PATH=$dir:\"\$PATH\" ;;"
    printf '%s\n' "esac"
    printf 'export pnpm_config_script_shell=%s\n' "$(shell_quote "$TC_SHELL")"
    if [ "$preload" -eq 1 ]; then
      # Added once per shell tree, and only while the file exists.
      printf 'export TC_NODE_PRELOAD=%s\n' "$(shell_quote "$PRELOAD")"
      printf '%s\n' 'if [ -r "$TC_NODE_PRELOAD" ]; then'
      printf '%s\n' '  case " ${NODE_OPTIONS:-} " in'
      printf '%s\n' '    *" --require $TC_NODE_PRELOAD "*) ;;'
      printf '%s\n' '    *) export NODE_OPTIONS="${NODE_OPTIONS:+$NODE_OPTIONS }--require $TC_NODE_PRELOAD" ;;'
      printf '%s\n' '  esac'
      printf '%s\n' 'fi'
    fi
    printf '%s\n' "$BLOCK_END"
  } > "$block"
  put_block "$rc" "$block"
  rm -f "$block"
}
if [ "$write_rc" -eq 1 ]; then
  for rc in "${rc_files[@]}"; do
    write_env_block "$rc"
  done
  echo "Wrote the tc block to: ${rc_files[*]}"
fi

# npm and pnpm 9/10 read script-shell from the user ~/.npmrc. Never overwrite a script shell
# someone else configured.
if [ "$write_npm" -eq 1 ] && command -v npm >/dev/null 2>&1; then
  # shellcheck disable=SC2016
  case "$TC_SHELL" in
    *'${'* | *';'* | *'#'* | *\\*)
      echo "Refused: .npmrc cannot carry \${, ;, # or a backslash, so npm and pnpm 9/10 are not activated: $TC_SHELL"
      ;;
    *)
      case "$npm_current" in
        "$TC_SHELL") ;;
        "") npm config set script-shell "$TC_SHELL" --location=user ;;
        *) echo "Skipped npm: script-shell is already set to $npm_current (not tc). Set it yourself if you want tc there." ;;
      esac
      ;;
  esac
fi

# The command that runs this installer again. A release archive may be a temporary download.
if [ -f "$PREBUILT" ]; then
  again="curl -fsSL https://raw.githubusercontent.com/chsotelo/testcache/main/scripts/get.sh | ${PREFIX:+PREFIX=$(shell_quote "$BASE") }sh -s -- --global"
else
  again="${PREFIX:+PREFIX=$(shell_quote "$BASE") }$(shell_quote "$SCRIPT_DIR/install.sh") --global"
fi
off="$(shell_quote "$UNINSTALLER") --keep-binary"

detect_activation
if [ "$block_preload" -eq 1 ]; then
  echo "Active: every Vitest single run goes through tc (in new shells). Turn it off with: $off"
elif [ "${#blocks[@]}" -gt 0 ]; then
  echo "Active: package scripts only, without the Node preload (in new shells). Add it with: $again"
elif [ "$npm_is_tc" -eq 1 ]; then
  echo "Active: npm and pnpm 9/10 package scripts only. Activate the rest with: $again"
else
  echo "Not activated machine-wide. Activate with: $again"
  if [ "$in_path" -eq 0 ]; then
    echo "Note: $INSTALL_DIR is not in PATH. Add it to run tc by name: export PATH=$(shell_quote "$INSTALL_DIR"):\"\$PATH\""
  fi
fi
