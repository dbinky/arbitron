#!/usr/bin/env bats

# Signal handling in every scripts/arb script (POSIX sh). A trap that only
# cleans up on a signal returns to the script, which runs on without its
# working files; a script with no signal trap skips its EXIT cleanup. So a
# script that traps at all uses exactly these two forms, each on its own line:
#   trap 'trap "" HUP INT TERM; <cleanup>' EXIT   (no signal cuts cleanup short)
#   trap 'exit 1' HUP INT TERM                    (a signal ends the script)
# and has both. Any other line that uses trap fails, so a multi-line trap, a
# trap after other commands on a line, or a reset (trap - TERM) is refused.

ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"

# check <file>: prints each offending line; nothing when the file conforms.
check() {
  awk -v f="$1" '
    /^[[:space:]]*#/ { next }
    !/(^|[^[:alnum:]_-])trap([[:space:]]|$)/ { next }
    /^[[:space:]]*trap '\''trap "" HUP INT TERM; [^'\'']*'\'' EXIT$/ { ex++; next }
    /^[[:space:]]*trap '\''exit 1'\'' HUP INT TERM$/ { sig++; next }
    { print f ":" FNR ": " $0 }
    END { if (ex + sig > 0 && (ex != 1 || sig != 1)) print f ": needs exactly one EXIT cleanup and one signal trap" }
  ' "$1"
}

@test "traps: every scripts/arb script handles signals in the two allowed forms" {
  out=""
  for f in "$ROOT"/scripts/arb/*.sh "$ROOT"/scripts/arb/lib/*.sh; do
    out="$out$(check "$f")"
  done
  [ -z "$out" ] || { printf '%s\n' "$out"; false; }
}

@test "traps: the check refuses what it must" {
  d="$BATS_TEST_TMPDIR"
  printf "%s\n" "trap 'rm -rf \"\$TMP\"' EXIT HUP INT TERM" > "$d/combined.sh"
  printf "%s\n" "trap 'rm -rf \"\$TMP\"' EXIT" "trap 'exit 1' HUP INT TERM" > "$d/unguarded.sh"
  printf "%s\n" "trap 'trap \"\" HUP INT TERM; rm -rf \"\$TMP\"' EXIT" > "$d/nosignal.sh"
  printf "%s\n" "trap 'exit 1' HUP INT TERM" > "$d/noexit.sh"
  printf "%s\n" "trap 'trap \"\" HUP INT TERM; rm -rf \"\$TMP\"' EXIT" "trap 'exit 1' HUP INT TERM" "trap - TERM" > "$d/reset.sh"
  printf "%s\n" "trap 'trap \"\" HUP INT TERM; rm -rf \"\$TMP\"' EXIT" "x=1; trap 'exit 1' HUP INT TERM" > "$d/inline.sh"
  printf "%s\n" "trap 'trap \"\" HUP INT TERM; rm -rf" "  \"\$TMP\"' EXIT" "trap 'exit 1' HUP INT TERM" > "$d/multiline.sh"
  for f in combined unguarded nosignal noexit reset inline multiline; do
    [ -n "$(check "$d/$f.sh")" ] || { echo "accepted: $f"; false; }
  done
  printf "%s\n" "# a trap in a comment" "trap 'trap \"\" HUP INT TERM; rm -rf \"\$TMP\"' EXIT" "  trap 'exit 1' HUP INT TERM" > "$d/good.sh"
  [ -z "$(check "$d/good.sh")" ]
  printf 'echo no traps here\n' > "$d/none.sh"
  [ -z "$(check "$d/none.sh")" ]
}
