#!/bin/sh
# plan-progress.sh: where an ARB-slice stands in its approved plan (design §7,
# §9 ARB-slice: "implement one task per pass"). A doer ticks a task's steps in
# the plan file as it finishes them; this script reads the plan at the work
# tree's HEAD and reports the next task, so the loop is driven by a script,
# never by a doer's own claim.
#
#   plan-progress.sh --init-key <key> --slice-key <key>
#
# TRUSTED (trust.sh): the init output at --init-key, and the plan record
# slice-check.sh wrote for this run, which the slice object at --slice-key
# only names (arb_load_plan). The plan at HEAD is read from the trusted repo
# (the work tree's HEAD fetched into it), never from the work tree. Uncommitted
# edits are not seen: a pass counts only once it is committed.
#
# stdin: the variable snapshot (one JSON object). Nothing else on it is read.
#
# RULE. The plan at HEAD may differ from the approved copy only in the boxes of
# step lines: "[ ]", "[x]", "[X]" and "[n/a]" are interchangeable; every other
# byte must match. Anything else (a step added, removed or reworded, a task
# renamed, the front matter changed) is verdict "edited": the plan a pass
# reports against is not the plan that was approved.
#
# Tasks and steps are parsed exactly as slice-check.sh parses them: a task is a
# "## Task ..." heading (levels 2-4) and runs to the next heading; a step is a
# "- [ ]" / "* [ ]" line inside a task. A step counts as done when its box is
# "[x]", "[X]" or "[n/a]".
#
# stdout (one JSON object):
#   verdict     ok | edited
#   head_sha    the commit read
#   plan_file   the plan's path relative to the work tree
#   tasks       [{index, title, line, done, total}]   (verdict ok only)
#   next_task   {index, title} of the first task with an open step, or null
#   remaining   how many tasks still have an open step
#   complete    true when every step of every task is done
#   detail      for edited: the first differing line (number and texts)
# Exit 2: bad input (nothing printed). Exit 1: the trusted state cannot be
# read (no init, no approved plan record, the plan is outside the work tree
# or missing at HEAD, a git failure); nothing is printed.
set -eu

die() { echo "plan-progress: $*" >&2; exit 2; }
fail() { echo "plan-progress: $*" >&2; exit 1; }
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=/dev/null # trust.sh, a sibling; checked on its own
. "$HERE/trust.sh"

INIT_KEY="" SLICE_KEY=""
while [ $# -gt 0 ]; do
  case "$1" in
    --init-key) [ $# -ge 2 ] || die "--init-key needs a key"; INIT_KEY="$2"; shift ;;
    --slice-key) [ $# -ge 2 ] || die "--slice-key needs a key"; SLICE_KEY="$2"; shift ;;
    *) die "unknown argument: $1" ;;
  esac
  shift
done
[ -n "$INIT_KEY" ] || die "--init-key not given"
[ -n "$SLICE_KEY" ] || die "--slice-key not given"

IN="$(tr '\000' '\001')"
printf '%s' "$IN" | jq -se 'length == 1 and (.[0] | type) == "object"' >/dev/null 2>&1 ||
  die "stdin is not exactly one JSON object"

arb_trusted_root || fail "$ARB_ERR"
arb_load_init "$IN" "$INIT_KEY" || fail "$ARB_ERR"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
arb_load_plan "$(arb_getpath "$IN" "$SLICE_KEY")" "$TMP" || fail "$ARB_ERR"
arb_sync || fail "$ARB_ERR"

ABS="$(jq -r '.plan_file // "" | tostring' "$TMP/plan.json")"
case "$ABS" in
  "$INIT_WORK"/?*) REL="${ABS#"$INIT_WORK"/}" ;;
  *) fail "the approved plan is not inside the work tree: $ABS" ;;
esac
case "/$REL/" in */../*|*/./*|*//*) fail "the approved plan path is not normalised: $REL" ;; esac

# The blob at HEAD, size-checked before it is read (slice-check's 2 MiB cap).
tg cat-file -e "$ARB_HEAD:$REL" 2>/dev/null || fail "the plan $REL is missing at HEAD $ARB_HEAD"
[ "$(tg cat-file -t "$ARB_HEAD:$REL")" = blob ] || fail "the plan $REL is not a file at HEAD"
SIZE="$(tg cat-file -s "$ARB_HEAD:$REL")" || fail "cannot read the plan at HEAD"
[ "$SIZE" -le 2097152 ] || fail "the plan at HEAD is over 2 MiB"
tg cat-file blob "$ARB_HEAD:$REL" > "$TMP/head.md" || fail "cannot read the plan at HEAD"

# Every step box becomes "[ ]"; the rest of the line is kept byte for byte.
# Front matter is normalised too, but slice-check rejects steps there, and the
# comparison is of whole files, so a box in the front matter only matches
# itself.
norm() {
  LC_ALL=C sed -E 's/^([ \t]*[-*] \[)(x|X|n\/a)\]/\1 ]/' "$1"
}
norm "$TMP/plan.md" > "$TMP/a.norm"
norm "$TMP/head.md" > "$TMP/b.norm"

if ! cmp -s "$TMP/a.norm" "$TMP/b.norm"; then
  # The first differing line, for the doer's feedback. Both texts cut to 300.
  # shellcheck disable=SC2016
  awk 'NR == FNR { a[NR] = $0; na = NR; next }
       { b[FNR] = $0; nb = FNR }
       END {
         n = (na > nb) ? na : nb
         for (i = 1; i <= n; i++) if (!(i in a) || !(i in b) || a[i] != b[i]) {
           print i; print (i in a) ? substr(a[i], 1, 300) : "<end of file>"
           print (i in b) ? substr(b[i], 1, 300) : "<end of file>"; exit
         }
       }' "$TMP/a.norm" "$TMP/b.norm" > "$TMP/diff"
  jq -n -c --arg head "$ARB_HEAD" --arg rel "$REL" --rawfile d "$TMP/diff" '
    ($d | split("\n")) as $l
    | {verdict: "edited", head_sha: $head, plan_file: $rel,
       tasks: [], next_task: null, remaining: null, complete: false,
       detail: {line: ($l[0] | tonumber), approved: $l[1], head: $l[2]}}'
  exit 0
fi

# Tasks and their steps, as slice-check.sh reads them.
# shellcheck disable=SC2016
awk '
  /^#{2,4}[ \t]+Task([^A-Za-z0-9_]|$)/ { cur = NR; t = $0; sub(/^#+[ \t]+/, "", t); print "T\t" NR "\t" t; next }
  /^#{1,6}[ \t]/ { cur = ""; next }
  /^[ \t]*[-*] \[[^]]{0,4}\]/ {
    s = $0; sub(/^[ \t]*[-*] \[/, "", s); box = s; sub(/\].*$/, "", box); rest = substr(s, length(box) + 2)
    if (rest ~ /^\(/) next
    if (cur == "") next
    if (box == " ") print "O\t" cur
    else if (box == "x" || box == "X" || box == "n/a") print "D\t" cur
  }
' "$TMP/head.md" > "$TMP/tasks.tsv"

jq -R -s -c --arg head "$ARB_HEAD" --arg rel "$REL" '
  [split("\n")[] | select(length > 0) | split("\t")] as $rows
  | [$rows[] | select(.[0] == "T")] as $ts
  | [range(0; $ts | length) as $i | $ts[$i] as $t
     | ($t[1] | tonumber) as $ln
     | ([$rows[] | select(.[0] == "D" and (.[1] | tonumber) == $ln)] | length) as $d
     | ([$rows[] | select(.[0] == "O" and (.[1] | tonumber) == $ln)] | length) as $o
     | {index: ($i + 1), title: $t[2], line: $ln, done: $d, total: ($d + $o)}] as $tasks
  | ([$tasks[] | select(.done < .total)]) as $open
  | {verdict: "ok", head_sha: $head, plan_file: $rel, tasks: $tasks,
     next_task: (if ($open | length) > 0 then {index: $open[0].index, title: $open[0].title} else null end),
     remaining: ($open | length),
     complete: (($tasks | length) > 0 and ($open | length) == 0),
     detail: null}' "$TMP/tasks.tsv"
