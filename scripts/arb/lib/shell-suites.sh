#!/bin/sh
# shell-suites.sh: which shell test suites a change can reach, for the scripts
# gate of the per-task gate (gates.sh).
#
#   shell-suites.sh <snapshot dir> <suites file> <changed-paths file>
#
# The snapshot is the tree at the head; the files hold one path per line,
# relative to it. stdout: {"mode": "some"|"all", "reason": "<text>", "suites":
# ["<path>", ...]}, the suites in the order given; with all, every one. Exit 0
# with a result, 2 on bad input or a failed tool, and then stdout is empty: the
# caller runs every suite.
#
# A file reaches a changed one when its text holds the changed file's base name
# as a whole word (so also its path), or the name of a file that reaches it. A
# *.bash file counts by its stem as well: bats loads it so. Only files under
# samples/, scripts/ and tests/ are followed, and only changes there count.
# Comments count, and so do files that share a base name: a suite too many is
# only slow. The mode is all when a changed path reaches no suite or is gone,
# when it is a helper of tests/arb or a tool of the gate itself, and when the
# tree holds a symlink.
#
# It only reads the snapshot, as text. Nothing of the branch is run.
set -eu

die() { printf 'shell-suites: %s\n' "$*" >&2; exit 2; }
[ $# -eq 3 ] || die "usage: shell-suites.sh <snapshot dir> <suites file> <changed-paths file>"
TMP="$(mktemp -d)" || die "cannot make a working directory"
trap 'trap "" HUP INT TERM; rm -rf "$TMP"' EXIT
trap 'exit 1' HUP INT TERM
[ -s "$2" ] && cat "$2" > "$TMP/suites" || die "no list of suites: $2"
[ -f "$3" ] && cat "$3" > "$TMP/changed" || die "no list of changed paths: $3"
cd "$1" 2>/dev/null || die "no snapshot: $1"
# One byte per character, whatever the locale or the bytes of a file.
LC_ALL=C; export LC_ALL
while IFS= read -r f; do [ -f "$f" ] || die "not a suite of the snapshot: $f"; done < "$TMP/suites"

# answer <mode> <reason> <suites>: the result; the only text on stdout.
answer() {
  jq -n --arg m "$1" --arg r "$2" --rawfile s "$3" \
    '{mode: $m, reason: $r, suites: ($s | split("\n") | map(select(. != "")))}' > "$TMP/answer" || die "cannot write the answer"
  cat "$TMP/answer"
  exit 0
}
all() { answer all "$1" "$TMP/suites"; }

# search <out> <grep args...>: grep, but only "no match" may leave <out> empty.
search() {
  _out="$1"; shift
  _rc=0; grep "$@" > "$_out" || _rc=$?
  [ "$_rc" -le 1 ] || die "cannot search the snapshot (grep: exit $_rc)"
}

# reach <path> <dir>...: $TMP/seen, that file and every file that reaches it.
reach() {
  printf '%s\n' "$1" > "$TMP/seen"
  shift
  cp "$TMP/seen" "$TMP/new"
  while [ -s "$TMP/new" ]; do
    # The words that stand for a file: its base name, and a *.bash file's stem.
    sed 's|.*/||; p; s/\.bash$//' "$TMP/new" > "$TMP/names"
    search "$TMP/hits" -rlwF -f "$TMP/names" -- "$@"
    search "$TMP/new" -vxF -f "$TMP/seen" "$TMP/hits"
    cat "$TMP/new" >> "$TMP/seen"
  done
}

search "$TMP/paths" -E '^(samples|scripts|tests)/' "$TMP/changed"
[ -s "$TMP/paths" ] || all "no path changed under samples/, scripts/ or tests/"
set --
for d in samples scripts tests; do
  if [ -e "$d" ] || [ -L "$d" ]; then set -- "$@" "$d"; fi
done
find "$@" -type l > "$TMP/links" || die "cannot list the snapshot"
[ ! -s "$TMP/links" ] || all "a symlink in the tree cannot be followed: $(head -n 1 "$TMP/links")"

: > "$TMP/reached"
while IFS= read -r c; do
  case "$c" in
    tests/arb/*.bash) all "$c is shared by the suites" ;;
    */gates.sh|*/trust.sh|*/risk.sh|*/tamper-gate.sh|*/gate-container.sh|*/gate-seccomp.json|*/gate-reaper.sh|*/shell-suites.sh)
      all "$c is a tool of the gate itself" ;;
  esac
  [ -f "$c" ] || all "$c is gone at the head"
  reach "$c" "$@"
  search "$TMP/mine" -xF -f "$TMP/seen" "$TMP/suites"
  [ -s "$TMP/mine" ] || all "$c reaches no suite"
  cat "$TMP/mine" >> "$TMP/reached"
done < "$TMP/paths"
search "$TMP/some" -xF -f "$TMP/reached" "$TMP/suites"
answer some "the suites that reach the changed files" "$TMP/some"
