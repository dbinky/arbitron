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
# *.bash file counts by its stem as well: bats loads it so. So does a name
# whose part after the last dash is a variable (mutate-$L.sh, mutate-"${L}".sh).
# Only files under
# samples/, scripts/ and tests/ are followed, and only changes there count.
# Files that share a base name all count: a suite too many is only slow. Not
# followed is what no suite runs: documents, Go files and whole-line comments.
#   The mode is all when a changed path reaches no suite or is gone, when it is
# tests/arb/helpers.bash, a file bats loads unnamed or a tool of the gate itself,
# and when the tree holds a symlink or a suite or changed path is not UTF-8. A path only other gates test (see OTHERS) adds nothing instead, but
# no suite at all is never an answer: that is all too.
#
# It only reads the snapshot, as text. Nothing of the branch is run.
set -eu

# Suites that read scripts by glob, so that no name leads to them: traps.bats
# checks every script of scripts/arb, install-lib.bats lists its lib and greps
# all of scripts/. Every change under scripts/ adds them.
GLOB_SUITES="tests/arb/install-lib.bats
tests/arb/traps.bats"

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
# jq writes another name for one that is not UTF-8: it could be that of a suite.
for f in suites changed; do
  jq -Rsj . "$TMP/$f" | cmp -s - "$TMP/$f" || all "a path of the $f is not valid UTF-8"
done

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
    (cd "$TMP/text" && search "$TMP/hits" -rlwF -f "$TMP/names" -- "$@") || exit 2
    # And a name made of a prefix and a variable: mutate-$L.sh for mutate-go.sh.
    sed -n 's|.*/||; s/[][\\.*^$+?(){}|]/\\&/g; s/-[^-.]*\(\\\.[^-]*\)$/-[^[:alnum:][:space:]]*\\$[^[:space:]]*\1/p' "$TMP/new" > "$TMP/made"
    (cd "$TMP/text" && search "$TMP/hits.made" -rlE -f "$TMP/made" -- "$@") || exit 2
    sort -u "$TMP/hits" "$TMP/hits.made" > "$TMP/hits.all" || die "cannot sort the files found"
    search "$TMP/new" -vxF -f "$TMP/seen" "$TMP/hits.all"
    cat "$TMP/new" >> "$TMP/seen"
  done
}

# OTHERS: the paths only other gates test, so that reaching no suite is no doubt.
# tests/ci is not one: a suite here names one of its fixture directories.
others() {
  case "$1" in tests/deploy/*|tests/install/*|tests/release/*|tests/ops/*|tests/canary/*|samples/*.go) ;; *) return 1 ;; esac
}

search "$TMP/paths" -E '^(samples|scripts|tests)/' "$TMP/changed"
[ -s "$TMP/paths" ] || all "no path changed under samples/, scripts/ or tests/"
set --
for d in samples scripts tests; do
  if [ -e "$d" ] || [ -L "$d" ]; then set -- "$@" "$d"; fi
done
find "$@" -type l > "$TMP/links" || die "cannot list the snapshot"
[ ! -s "$TMP/links" ] || all "a symlink in the tree cannot be followed: $(head -n 1 "$TMP/links")"

# What is followed: a copy without documents, Go files and comment lines.
mkdir "$TMP/text" && cp -R -- "$@" "$TMP/text/" || die "cannot copy the snapshot"
find "$TMP/text" -type f \( -name '*.md' -o -name '*.go' \) -exec rm -f {} + &&
  find "$@" -type f \( -name '*.sh' -o -name '*.bash' -o -name '*.bats' -o -name '*.pl' \) -exec env TEXT="$TMP/text" awk '
    FNR == 1 { if (out) close(out); out = ENVIRON["TEXT"] "/" FILENAME; printf "" > out }
    !/^[ \t]*#/ { print > out }' {} + || die "cannot prepare the snapshot"

: > "$TMP/reached"
while IFS= read -r c; do
  case "$c" in
    # bats runs setup_suite.bash of a suite's directory, and load.bash of a
    # directory given to bats_load_library: no text names them.
    tests/arb/helpers.bash|*/setup_suite.bash|*/load.bash) all "$c is shared by the suites" ;;
    */gates.sh|*/trust.sh|*/risk.sh|*/tamper-gate.sh|*/gate-container.sh|*/gate-seccomp.json|*/gate-reaper.sh|*/shell-suites.sh)
      all "$c is a tool of the gate itself" ;;
  esac
  [ -f "$c" ] || all "$c is gone at the head"
  reach "$c" "$@"
  search "$TMP/mine" -xF -f "$TMP/seen" "$TMP/suites"
  if [ ! -s "$TMP/mine" ]; then
    if others "$c"; then continue; fi
    all "$c reaches no suite"
  fi
  cat "$TMP/mine" >> "$TMP/reached"
  case "$c" in scripts/*) printf '%s\n' "$GLOB_SUITES" >> "$TMP/reached" ;; esac
done < "$TMP/paths"
search "$TMP/some" -xF -f "$TMP/reached" "$TMP/suites"
[ -s "$TMP/some" ] || all "no change reaches a suite"
answer some "the suites that reach the changed files" "$TMP/some"
