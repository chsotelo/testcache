#!/usr/bin/env bash
# Deactivates tc machine-wide and removes it. The integrations are reverted first: with a
# script shell pointing at a missing tc-shell, every npm and pnpm script would fail.
#   ./scripts/uninstall.sh                remove the integrations, then the binaries
#   ./scripts/uninstall.sh --keep-binary  remove the integrations only
set -euo pipefail

# The installed copy lives in <prefix>/lib/testcache and removes that prefix. A copy run from a
# checkout or a release archive uses PREFIX, like the installer.
SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
case "$SCRIPT_DIR" in
  */lib/testcache) BASE="${SCRIPT_DIR%/lib/testcache}" ;;
  *) BASE="${PREFIX:-$HOME/.local}" ;;
esac
INSTALL_DIR="$BASE/bin"
TC_BIN="$INSTALL_DIR/tc"
TC_SHELL="$INSTALL_DIR/tc-shell"
LIB_DIR="$BASE/lib/testcache"
PRELOAD="$LIB_DIR/node-preload.cjs"
ZSHENV="${ZDOTDIR:-$HOME}/.zshenv"
# shellcheck source=scripts/rcblock.sh
. "$SCRIPT_DIR/rcblock.sh"

keep_binary=0
case "${1:-}" in
  "") ;;
  --keep-binary) keep_binary=1 ;;
  *) echo "usage: $0 [--keep-binary]" >&2; exit 2 ;;
esac

# Both files are checked before either is changed.
for rc in "$ZSHENV" "$HOME/.bashrc"; do
  check_rc "$rc" || exit 1
done
for rc in "$ZSHENV" "$HOME/.bashrc"; do
  if remove_block "$rc"; then
    echo "Removed the tc block from $rc (open a new shell, or: unset pnpm_config_script_shell)"
  fi
done

if command -v npm >/dev/null 2>&1; then
  # npm 11 refuses `npm config get script-shell` ("protected"): read the file directly.
  npmrc="$(npm config get userconfig 2>/dev/null || echo "$HOME/.npmrc")"
  current=""
  if [ -f "$npmrc" ]; then
    current="$(sed -n 's/^[[:space:]]*script-shell[[:space:]]*=[[:space:]]*//p' "$npmrc" | tail -1)"
  fi
  if [ -n "$current" ] && { [ "$current" = "$TC_SHELL" ] || [ "$current" -ef "$TC_SHELL" ]; }; then
    npm config delete script-shell --location=user
    echo "Removed script-shell from the user .npmrc"
  fi
fi

# The Node preload is emptied, not deleted: a shell opened while it was active still names it
# in NODE_OPTIONS, and Node refuses to start when a --require'd file is missing.
if [ -f "$PRELOAD" ]; then
  tmp="$(mktemp "$(dirname "$PRELOAD")/.node-preload.XXXXXX")"
  printf '%s\n' "// tc was deactivated. This empty file keeps Node working in shells opened before that:" \
    "// they still load it through NODE_OPTIONS. Delete it once those shells are closed." > "$tmp"
  chmod 644 "$tmp"
  mv -f "$tmp" "$PRELOAD"
  echo "Emptied $PRELOAD (delete it once every shell opened before now is closed)"
fi

# Anything still pointing at tc-shell that this script did not write (e.g. added by hand).
leftover=""
for rc in "$HOME/.npmrc" "$ZSHENV" "$HOME/.zprofile" "$HOME/.zshrc" "$HOME/.bashrc" "$HOME/.profile"; do
  if [ -f "$rc" ] && grep -q 'tc-shell' "$rc"; then
    leftover="$leftover $rc"
  fi
done
if [ -n "$leftover" ]; then
  echo "tc-shell is still referenced in:$leftover" >&2
  echo "Remove those lines, then run this again. The binaries were kept so scripts keep working." >&2
  exit 1
fi

if [ "$keep_binary" -eq 1 ]; then
  exit 0
fi
# Shells opened before now still name tc-shell as their script shell. Like the preload, it
# stays as a tiny file that does what it did without tc.
if [ -e "$TC_SHELL" ] || [ -L "$TC_SHELL" ]; then
  tmp="$(mktemp "$INSTALL_DIR/.tc-shell.XXXXXX")"
  printf '%s\n' '#!/bin/sh' \
    '# tc was removed. This keeps package scripts working in shells opened before that.' \
    '# Delete it once those shells are closed.' \
    'exec /bin/sh "$@"' > "$tmp"
  chmod 755 "$tmp"
  mv -f "$tmp" "$TC_SHELL"
  echo "Replaced $TC_SHELL with a pass-through to /bin/sh (delete it once every shell opened before now is closed)"
fi
for target in "$TC_BIN" "$LIB_DIR/uninstall.sh" "$LIB_DIR/rcblock.sh"; do
  if [ -e "$target" ] || [ -L "$target" ]; then
    rm -f "$target"
    echo "Removed $target"
  fi
done
