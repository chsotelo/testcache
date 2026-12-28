# shellcheck shell=bash
# Sourced by install.sh and uninstall.sh, which set ZSHENV first: safe edits of the managed
# block in a shell rc file, and reading of the user .npmrc. A file that is a symlink
# (dotfiles) is edited where it points to, keeping its mode.

BLOCK_BEGIN="# >>> testcache (tc) >>>"
BLOCK_END="# <<< testcache (tc) <<<"

# Every file a tc block may be in. bash login shells read the first of the last three.
# shellcheck disable=SC2034
ALL_RC=("$ZSHENV" "$HOME/.bashrc" "$HOME/.bash_profile" "$HOME/.bash_login" "$HOME/.profile")

# shell_quote prints $1 as one POSIX shell word that nothing inside can expand.
shell_quote() {
  printf "'"
  printf '%s' "$1" | sed "s/'/'\\\\''/g"
  printf "'"
}

user_npmrc() {
  if command -v npm >/dev/null 2>&1; then
    npm config get userconfig 2>/dev/null || echo "$HOME/.npmrc"
  else
    echo "${NPM_CONFIG_USERCONFIG:-$HOME/.npmrc}"
  fi
}

# npmrc_shell prints the script-shell of the npmrc file $1, unquoted, as npm reads it. npm 11
# refuses `npm config get script-shell` ("protected"), so the file is read directly.
npmrc_shell() {
  local value
  [ -f "$1" ] || return 0
  value="$(sed -n 's/^[[:space:]]*script-shell[[:space:]]*=[[:space:]]*//p' "$1" | tail -1)"
  value="${value%"${value##*[![:space:]]}"}"
  case "$value" in
    \"*\") value="${value#?}"; value="$(printf '%s' "${value%?}" | sed 's/\\\(["\\]\)/\1/g')" ;;
    \'*\') value="${value#?}"; value="${value%?}" ;;
  esac
  # The patterns match the text as written in the file.
  # shellcheck disable=SC2016,SC2088
  case "$value" in
    '~/'*) value="$HOME/${value#??}" ;;
    '${HOME}/'*) value="$HOME/${value#*/}" ;;
  esac
  printf '%s\n' "$value"
}

# resolve_link prints the file a chain of symlinks ends at.
resolve_link() {
  local path="$1" target hops=0
  while [ -L "$path" ]; do
    target="$(readlink "$path")"
    case "$target" in
      /*) path="$target" ;;
      *) path="$(dirname "$path")/$target" ;;
    esac
    hops=$((hops + 1))
    [ "$hops" -lt 40 ] || { echo "too many levels of symlinks: $1" >&2; return 1; }
  done
  printf '%s\n' "$path"
}

has_block() {
  [ -f "$1" ] && grep -qxF "$BLOCK_BEGIN" "$1"
}

# block_has_preload is true when the tc block of $1 activates the Node preload.
block_has_preload() {
  [ -f "$1" ] && awk -v b="$BLOCK_BEGIN" -v e="$BLOCK_END" '
    $0==b{on=1} $0==e{on=0} on && /^export TC_NODE_PRELOAD=/{found=1} END{exit !found}' "$1"
}

# check_rc fails, before anything is changed, when a file cannot be edited safely: without the
# end marker everything after the begin marker would be deleted.
check_rc() {
  local target
  target="$(resolve_link "$1")" || return 1
  [ -e "$target" ] || return 0
  if ! awk -v b="$BLOCK_BEGIN" -v e="$BLOCK_END" \
    '$0==b{if(open)bad=1; open=1} $0==e{open=0} END{exit (bad || open)}' "$target"; then
    {
      echo "$1: the line \"$BLOCK_BEGIN\" has no matching \"$BLOCK_END\" line."
      echo "Nothing was changed. Restore the end line, or delete the begin line and the tc lines below it, then run this again."
    } >&2
    return 1
  fi
  [ -w "$target" ] || { echo "$1 is not writable. Nothing was changed." >&2; return 1; }
}

strip_block() {
  awk -v b="$BLOCK_BEGIN" -v e="$BLOCK_END" '$0==b{skip=1} !skip{print} $0==e{skip=0}' "$1"
}

# replace_content writes the file $2 over $1 atomically, keeping the mode of $1.
replace_content() {
  local target="$1" content="$2" tmp
  if [ -f "$target" ] && cmp -s "$content" "$target"; then
    return 0
  fi
  tmp="$(mktemp "$(dirname "$target")/.tc-rc.XXXXXX")"
  if [ -f "$target" ]; then
    cp -p "$target" "$tmp"
  else
    chmod 644 "$tmp"
  fi
  cat "$content" > "$tmp"
  mv -f "$tmp" "$target"
}

# backup_rc keeps the first copy of the user's file without any tc block. An existing backup is
# never replaced: a later one could only be worse.
backup_rc() {
  local rc="$1" target="$2" clean
  [ -f "$target" ] && [ ! -e "$rc.tc-backup" ] || return 0
  clean="$(mktemp)"
  strip_block "$target" > "$clean"
  if [ -s "$clean" ]; then
    cp -p "$target" "$rc.tc-backup"
    cat "$clean" > "$rc.tc-backup"
  fi
  rm -f "$clean"
}

# put_block replaces the block of $1 with the file $2, in place, or appends it.
put_block() {
  local rc="$1" block="$2" target tmp
  target="$(resolve_link "$rc")"
  backup_rc "$rc" "$target"
  tmp="$(mktemp)"
  if has_block "$target"; then
    awk -v b="$BLOCK_BEGIN" -v e="$BLOCK_END" -v block="$block" '
      $0==b { skip=1; if (!done) { while ((getline line < block) > 0) print line; done=1 } }
      !skip { print }
      $0==e { skip=0 }' "$target" > "$tmp"
  else
    if [ -f "$target" ]; then
      awk '{ print }' "$target" > "$tmp"
    fi
    cat "$block" >> "$tmp"
  fi
  replace_content "$target" "$tmp"
  rm -f "$tmp"
}

# remove_block deletes the block of $1; false when it has none.
remove_block() {
  local target tmp
  target="$(resolve_link "$1")"
  has_block "$target" || return 1
  tmp="$(mktemp)"
  strip_block "$target" > "$tmp"
  replace_content "$target" "$tmp"
  rm -f "$tmp"
}
