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
#   --since <commit> --task <index>   (optional) also report the step
#   transitions from <commit>, an accepted earlier commit of this branch, to
#   HEAD: the loop accepts a pass only when it newly ticked a step of its own
#   task and ticked nothing elsewhere and reopened nothing (harden: none at
#   all). <commit> must be an ancestor of HEAD and hold the approved plan;
#   anything else is exit 1.
#
# stdin: the variable snapshot (one JSON object). Nothing else on it is read.
#
# RULE. The plan at HEAD must equal the approved copy byte for byte, except in
# the box of a STEP line: a "- [ ]" / "* [ ]" line (any indent) inside a task
# of the approved copy's body, parsed exactly as slice-check.sh parses it (a
# task is a "## Task ..." heading, levels 2-4, after the front matter, and
# runs to the next heading). In such a line only the box may change:
#   approved "[ ]", "[x]" or "[X]"  ->  "[ ]", "[x]" or "[X]"
#   approved "[n/a]"                ->  "[n/a]" (it stays skipped)
# A box anywhere else (front matter, prose, a non-task heading's section), a
# step added, removed or reworded, a task renamed, the final newline changed,
# or an open step turned into "[n/a]" is verdict "edited": the plan a pass
# reports against is not the plan that was approved. A doer cannot skip a
# step by marking it n/a; a conditional step whose condition does not hold is
# ticked "[x]". A step counts as done when its box is "[x]", "[X]" or an
# approved "[n/a]".
#
# stdout (one JSON object):
#   verdict     ok | edited
#   head_sha    the commit read
#   plan_file   the plan's path relative to the work tree
#   tasks       [{index, title, line, done, total}]   (verdict ok only)
#   next_task   {index, title} of the first task with an open step, or null
#   remaining   how many tasks still have an open step
#   done_steps  how many steps are done, over all tasks (a pass that ticks
#               nothing leaves it unchanged; null when edited)
#   delta       with --since: {since, task, newly_done, newly_done_in_task,
#               newly_done_elsewhere, reopened, in_order,
#               box_edits_outside_task, plan_blob_changed,
#               other_files_changed}; box_edits_outside_task: every box
#               edit that is not open to done in the task ([x] to [X]
#               anywhere included); in_order: the task's newly ticked steps
#               are its first open steps at <since>, in order (no skipping
#               ahead); plan_blob_changed: any byte of the plan changed (even
#               [x] to [X]); other_files_changed: paths changed since <since>
#               besides the plan. in_task, elsewhere, in_order and
#               box_edits_outside_task are null
#               without --task; delta is null without --since or when edited
#   complete    true when every step of every task is done
#   detail      for edited: {line, approved, head, reason}: the first
#               differing line (texts cut to 300 characters), or line null
#               with a reason when only the end of the file differs
# Exit 2: bad input (nothing printed). Exit 1: the trusted state cannot be
# read (no init, no approved plan record, the plan is outside the work tree
# or missing at HEAD, a git failure); nothing is printed.
set -eu

die() { echo "plan-progress: $*" >&2; exit 2; }
fail() { echo "plan-progress: $*" >&2; exit 1; }
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=/dev/null # trust.sh, a sibling; checked on its own
. "$HERE/trust.sh"

INIT_KEY="" SLICE_KEY="" SINCE="" TASK=""
while [ $# -gt 0 ]; do
  case "$1" in
    --init-key) [ $# -ge 2 ] || die "--init-key needs a key"; INIT_KEY="$2"; shift ;;
    --slice-key) [ $# -ge 2 ] || die "--slice-key needs a key"; SLICE_KEY="$2"; shift ;;
    --since) [ $# -ge 2 ] && [ -n "$2" ] || die "--since needs a commit (an empty value is never read as omitted)"; SINCE="$2"; shift ;;
    --task) [ $# -ge 2 ] && [ -n "$2" ] || die "--task needs a task index (an empty value is never read as omitted)"; TASK="$2"; shift ;;
    *) die "unknown argument: $1" ;;
  esac
  shift
done
[ -n "$INIT_KEY" ] || die "--init-key not given"
[ -n "$SLICE_KEY" ] || die "--slice-key not given"
if [ -n "$SINCE" ]; then
  # A whole-value check: a line-oriented grep would pass one good line of many.
  case "$SINCE" in *[!0-9a-f]*) die "--since must be a full commit id" ;; esac
  [ "${#SINCE}" -eq 40 ] || [ "${#SINCE}" -eq 64 ] || die "--since must be a full commit id"
fi
case "$TASK" in '') ;; *[!0-9]*|0*) die "--task must be a task index (1, 2, ...)" ;; esac
[ -z "$TASK" ] || [ -n "$SINCE" ] || die "--task needs --since"

IN="$(tr '\000' '\001')"
printf '%s' "$IN" | jq -se 'length == 1 and (.[0] | type) == "object"' >/dev/null 2>&1 ||
  die "stdin is not exactly one JSON object"

arb_trusted_root || fail "$ARB_ERR"
arb_load_init "$IN" "$INIT_KEY" || fail "$ARB_ERR"
TMP="$(mktemp -d)"
trap 'trap "" HUP INT TERM; rm -rf "$TMP"' EXIT
trap 'exit 1' HUP INT TERM
arb_load_plan "$(arb_getpath "$IN" "$SLICE_KEY")" "$TMP" || fail "$ARB_ERR"
arb_sync || fail "$ARB_ERR"
export GIT_LITERAL_PATHSPECS=1

ABS="$(jq -c '.plan_file // ""' "$TMP/plan.json")"
# Validated as JSON first: a control character (a newline jq -r would strip,
# an escaped NUL) is refused before the path ever reaches the shell.
printf '%s' "$ABS" | jq -e 'type == "string" and (explode | all(. >= 32 and . != 127))' >/dev/null 2>&1 ||
  fail "the approved plan path is not a plain string"
ABS="$(printf '%s' "$ABS" | jq -r .)"
case "$ABS" in
  "$INIT_WORK"/?*) REL="${ABS#"$INIT_WORK"/}" ;;
  *) fail "the approved plan is not inside the work tree: $ABS" ;;
esac
case "/$REL/" in */../*|*/./*|*//*) fail "the approved plan path is not normalised: $REL" ;; esac

# The approved copy, under the cap slice-check.sh approves with (defence in
# depth: a record written by an older slice-check may predate the cap).
[ "$(wc -c < "$TMP/plan.md")" -le 2097152 ] || fail "the approved plan is over 2 MiB"

# The entry at HEAD: a regular file (mode 100644 or 100755), never a symlink
# or a submodule, size-checked before it is read.
# Literal pathspecs: a recorded name such as ":x" or "*" names itself only.
# Exactly one entry, whose path is the recorded path, or nothing is read.
# read_plan_at <commit> <out> [label]: the plan's blob at <commit> into <out>.
read_plan_at() {
  _at="${3:-$1}"
  tg ls-tree -z --full-tree "$1" -- "$REL" > "$TMP/entry.z" ||
    fail "cannot read the tree at $_at"
  ENTRY=""
  if [ -s "$TMP/entry.z" ]; then
    [ "$(tr -cd '\000' < "$TMP/entry.z" | wc -c)" -eq 1 ] || fail "the plan path $REL names more than one entry at $_at"
    ENTRY="$(tr -d '\000' < "$TMP/entry.z")"
    [ "${ENTRY#*	}" = "$REL" ] || fail "the tree entry at $1 is not $REL"
  fi
  [ -n "$ENTRY" ] || fail "the plan $REL is missing at $_at"
  case "$ENTRY" in
    "100644 blob "*|"100755 blob "*) ;;
    *) fail "the plan $REL is not a regular file at $_at" ;;
  esac
  OID="${ENTRY#* blob }"; OID="${OID%%	*}"
  SIZE="$(tg cat-file -s "$OID")" || fail "cannot read the plan at $_at"
  [ "$SIZE" -le 2097152 ] || fail "the plan at $1 is over 2 MiB"
  tg cat-file blob "$OID" > "$2" || fail "cannot read the plan at $_at"
  [ "$(tr -d '\000' < "$2" | wc -c)" -eq "$SIZE" ] ||
    fail "the plan at $1 holds a NUL byte"
}
read_plan_at "$ARB_HEAD" "$TMP/head.md" HEAD

# One pass over both files, line by line. The approved copy decides which
# lines are steps (front matter skipped, tasks as slice-check.sh reads them).
# Output: E,line,approved,head,reason (split by \001) for the first
# difference, or T<tab>line<tab>title and D/O<tab>task-line<tab>step-line<tab>box rows.
# analyze <blob> <rows>
analyze() {
# shellcheck disable=SC2016
awk '
  function box_of(l,   s, b) {
    if (l !~ /^[ \t]*[-*] \[[^]]{0,4}\]/) return "\001"
    s = l; sub(/^[ \t]*[-*] \[/, "", s); b = s; sub(/\].*$/, "", b)
    if (substr(s, length(b) + 2) ~ /^\(/) return "\001"
    return b
  }
  function rest_of(l,   s) { s = l ""; sub(/^[ \t]*[-*] \[[^]]{0,4}\]/, "", s); return s }
  function lead_of(l,   s) { s = l ""; sub(/\[.*$/, "", s); return s }
  function cut(x) { x = x ""; gsub(/[\001\r]/, " ", x); return substr(x, 1, 300) }
  # Fields split by \001 (never in a line: control characters are cut out):
  # read with a non-blank IFS keeps empty fields, so a blank line stays a field.
  function edited(i, a, b, why) { printf "E\001%d\001%s\001%s\001%s\n", i, cut(a), cut(b), why; bad = 1; exit }
  # Lines are stored as strings ("" appended): awk compares two numeric-looking
  # input lines as numbers, so "001" would equal "1".
  NR == FNR { a[NR] = $0 ""; na = NR; next }
  { b[FNR] = $0 ""; nb = FNR }
  END {
    if (bad) exit
    fm = 0; fmend = 0
    if (na >= 1 && a[1] == "---") for (i = 2; i <= na; i++) if (a[i] == "---") { fmend = i; break }
    cur = ""
    n = (na > nb) ? na : nb
    for (i = 1; i <= n; i++) {
      if (!(i in a)) edited(i, "<end of file>", b[i], "a line was added")
      if (!(i in b)) edited(i, a[i], "<end of file>", "a line was removed")
      step = 0
      if (i > fmend) {
        if (a[i] ~ /^#{2,4}[ \t]+Task([^A-Za-z0-9_]|$)/) {
          cur = i; t = a[i]; sub(/^#+[ \t]+/, "", t); rows[++nr] = "T\t" i "\t" t
        } else if (a[i] ~ /^#{1,6}[ \t]/) {
          cur = ""
        } else if (cur != "") {
          ab = box_of(a[i])
          if (ab == " " || ab == "x" || ab == "X" || ab == "n/a") step = 1
        }
      }
      if (!step) { if ((a[i] "") != (b[i] "")) edited(i, a[i], b[i], "only step boxes may change"); continue }
      bb = box_of(b[i])
      if (bb == "\001" || (lead_of(a[i]) "") != (lead_of(b[i]) "") || (rest_of(a[i]) "") != (rest_of(b[i]) ""))
        edited(i, a[i], b[i], "only the box of a step may change")
      if (ab == "n/a") { if (bb != "n/a") edited(i, a[i], b[i], "an approved n/a step stays n/a"); rows[++nr] = "D\t" cur "\t" i "\t" bb; continue }
      if (bb == " ") rows[++nr] = "O\t" cur "\t" i "\t" bb
      else if (bb == "x" || bb == "X") rows[++nr] = "D\t" cur "\t" i "\t" bb
      else if (bb == "n/a") edited(i, a[i], b[i], "a step cannot be skipped as n/a; tick it [x] when it does not apply")
      else edited(i, a[i], b[i], "not a step box")
    }
    for (k = 1; k <= nr; k++) print rows[k]
  }
' "$TMP/plan.md" "$1" > "$2"
}
# same_end <blob>: the approved copy and <blob> end in the same byte.
same_end() {
  [ "$(tail -c 1 "$TMP/plan.md" | od -An -c | tr -d ' ')" = "$(tail -c 1 "$1" | od -An -c | tr -d ' ')" ]
}
analyze "$TMP/head.md" "$TMP/rows.tsv"

edited_out() { # <line|null> <approved> <head> <reason>
  jq -n -c --arg head_sha "$ARB_HEAD" --arg rel "$REL" --argjson line "$1" \
    --arg a "$2" --arg b "$3" --arg why "$4" '
    {verdict: "edited", head_sha: $head_sha, plan_file: $rel,
     tasks: [], next_task: null, remaining: null, done_steps: null, delta: null, complete: false,
     detail: {line: $line, approved: $a, head: $b, reason: $why}}'
  exit 0
}
if [ "$(head -c 1 "$TMP/rows.tsv")" = E ]; then
  SEP="$(printf '\001')"
  IFS="$SEP" read -r _ L A B W < "$TMP/rows.tsv"
  edited_out "$L" "$A" "$B" "$W"
fi
# Every line matched, so only the end can differ: the final newline.
same_end "$TMP/head.md" || edited_out null "" "" "the final newline changed"

# --since: the step transitions from an accepted commit to HEAD. The plan at
# <since> must itself be the approved plan (it was accepted), and <since> an
# ancestor of HEAD: a rewritten history is an error, never an empty delta.
printf '' > "$TMP/since.tsv"
HEAD_OID="" SINCE_OID="" OTHER=0
if [ -n "$SINCE" ]; then
  tg cat-file -e "$SINCE^{commit}" 2>/dev/null || fail "--since $SINCE is not a commit in the work tree's history"
  tg merge-base --is-ancestor "$SINCE" "$ARB_HEAD" || fail "--since $SINCE is not an ancestor of HEAD $ARB_HEAD"
  HEAD_OID="$OID"
  read_plan_at "$SINCE" "$TMP/since.md"
  SINCE_OID="$OID"
  # Paths the pass changed besides the plan: ticking boxes alone is not work.
  # arb_names refuses a path holding a control character (a newline would
  # otherwise count as two paths).
  _nrc=0
  arb_names "$TMP/changed" --no-renames "$SINCE" "$ARB_HEAD" -- || _nrc=$?
  [ "$_nrc" -eq 0 ] || fail "$ARB_ERR"
  OTHER="$(grep -cvxF -- "$REL" "$TMP/changed" || true)"
  analyze "$TMP/since.md" "$TMP/since.tsv"
  [ "$(head -c 1 "$TMP/since.tsv")" != E ] && same_end "$TMP/since.md" ||
    fail "the plan at --since $SINCE is not the approved plan"
fi

jq -R -s -c --arg head "$ARB_HEAD" --arg rel "$REL" --arg since "$SINCE" --arg task "$TASK" \
  --rawfile sincerows "$TMP/since.tsv" --arg hoid "$HEAD_OID" --arg soid "$SINCE_OID" --argjson other "$OTHER" '
  def steps($r): [$r[] | select(.[0] == "D" or .[0] == "O") | {task: (.[1] | tonumber), line: (.[2] | tonumber), done: (.[0] == "D"), box: .[3]}];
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
     done_steps: ([$tasks[].done] | add // 0),
     delta: (if $since == "" then null else
       ([$sincerows | split("\n")[] | select(length > 0) | split("\t")] | steps(.) | map({key: (.line | tostring), value: .}) | from_entries) as $before
       | ([$tasks[] | {key: (.line | tostring), value: .index}] | from_entries) as $idx
       | [steps($rows)[] | . + {was: $before[.line | tostring].done, was_box: $before[.line | tostring].box, index: $idx[.task | tostring]}] as $st
       | {since: $since, task: (if $task == "" then null else ($task | tonumber) end),
          newly_done: ([$st[] | select(.done and (.was | not))] | length),
          newly_done_in_task: (if $task == "" then null else ([$st[] | select(.done and (.was | not) and .index == ($task | tonumber))] | length) end),
          newly_done_elsewhere: (if $task == "" then null else ([$st[] | select(.done and (.was | not) and .index != ($task | tonumber))] | length) end),
          reopened: ([$st[] | select((.done | not) and .was)] | length),
          in_order: (if $task == "" then null else
            ([$st[] | select(.index == ($task | tonumber) and (.was | not))] | sort_by(.line)) as $open
            | ([$open[] | select(.done)] | length) as $k
            | ([$open[:$k][] | .done] | all) end),
          box_edits_outside_task: (if $task == "" then null else
            [$st[] | select(.box != .was_box)
                   | select((.index == ($task | tonumber) and .was_box == " " and .done) | not)] | length end),
          plan_blob_changed: ($hoid != $soid),
          other_files_changed: $other}
       end),
     complete: (($tasks | length) > 0 and ($open | length) == 0),
     detail: null}' "$TMP/rows.tsv"
