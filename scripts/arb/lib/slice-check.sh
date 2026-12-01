#!/bin/sh
# slice-check.sh: deterministic checker for one ARB slice plan (design §7).
#
# stdin (one JSON object):
#   plan_file   absolute path of the slice plan (required)
#   plans_dir   absolute directory holding the epic's other slice plans
#               (*.md, found by their front-matter slice id); needed to read
#               the producers of depends_on slices
#   work_dir    absolute repo path and
#   base_sha    commit of the base branch: consumed names are looked up there
#   max_tasks   task limit (default 8)
#
# stdout (one JSON object):
#   verdict      pass | reject | halt. halt (rule 5) wins over reject.
#   slice, depends_on, root_tests, scope_paths, tier, r3_areas, task_count,
#   tasks              [{title, line, real_steps, na_steps}]
#   consumes_resolved  [{name, via}] via = own | dep:<slice> | base
#   violations         [{rule, detail}] rule = 1..4 or "format"
#   halts              [{line, kind, text}]
# Exit 2: bad input (nothing printed). A malformed plan is a reject, not an
# error.
#
# PLAN FORMAT. A slice plan is markdown with YAML-subset front matter between
# a first line "---" and the next "---":
#
#   ---
#   slice: S02-dispatch                  required, the slice id
#   title: Dispatch a node               optional
#   depends_on: [S01-registry]           slices that must merge first
#   root_test: TestDispatch_Root         one name or a list (rule 1)
#   scope_paths: [adapter/runner/, cmd/arbitron/]   fixed scope; path prefixes
#   produces: [Dispatcher, NewDispatcher]           names this slice defines
#   consumes: [RunnerRegistry, thing.Existing]      names it uses, not its own
#   ---
#
# Values are a scalar, an inline list "[a, b]" or a block list of "  - a"
# lines; items may be quoted. Tasks are headings "## Task ..." (levels 2-4);
# a task runs until the next heading. Steps are "- [ ]", "- [x]" and, for a
# skipped conditional step, "- [n/a]" (exactly; "*" bullets also count).
#
# RULES.
#   1 vertical: at least one root test, each a Go test name (Test...), each
#     mentioned in the plan body.
#   2 small: at most max_tasks tasks; scope_paths present; at most one R3
#     area among them (risk.sh, a sibling of this script).
#   3 producers first: every consumed name is in produces, in the produces of
#     a depends_on slice, or defined (not just mentioned) on base_sha in a
#     non-test Go file or an exported TS/JS declaration. "pkg.Name" must be
#     defined in a directory named pkg. Every depends_on slice needs a plan;
#     a slice may not depend on itself.
#   4 real steps: at least one task, every task has at least one "- [ ]" or
#     "- [x]" step, and no malformed checkbox ("- [N/A]", "- [-]", ...).
#   5 gaps halt: a line that starts (after spaces and an optional "-"/"*"
#     bullet) with "GAP:" or "DECISION:" halts this slice. "NOTE:" never does.
set -eu

die() { echo "slice-check: $*" >&2; exit 2; }
HERE="$(cd "$(dirname "$0")" && pwd)"

IN="$(cat)"
printf '%s' "$IN" | jq -e 'type == "object"' >/dev/null 2>&1 || die "stdin is not a JSON object"
get() { printf '%s' "$IN" | jq -r --arg k "$1" '.[$k] // "" | tostring'; }

PLAN="$(get plan_file)"
PLANS_DIR="$(get plans_dir)"
WORK="$(get work_dir)"
BASE="$(get base_sha)"
MAX_TASKS="$(get max_tasks)"
[ -n "$MAX_TASKS" ] || MAX_TASKS=8
case "$MAX_TASKS" in ''|*[!0-9]*) die "max_tasks must be a non-negative integer" ;; esac

[ -n "$PLAN" ] || die "plan_file not set"
case "$PLAN" in /*) ;; *) die "plan_file must be absolute: $PLAN" ;; esac
[ -f "$PLAN" ] && [ -r "$PLAN" ] || die "plan_file not readable: $PLAN"
if [ -n "$PLANS_DIR" ]; then
  case "$PLANS_DIR" in /*) ;; *) die "plans_dir must be absolute" ;; esac
fi

BASE_SHA=""
if [ -n "$WORK" ] && [ -n "$BASE" ]; then
  git -C "$WORK" rev-parse --is-inside-work-tree >/dev/null 2>&1 || die "not a git worktree: $WORK"
  BASE_SHA="$(git -C "$WORK" rev-parse --verify -q "$BASE^{commit}")" || die "base_sha is not a commit: $BASE"
fi

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT HUP INT TERM

# fm_json <file>: the front matter as a JSON object, plus "_end" (the line of
# the closing ---) and "_error" (none | missing | unterminated).
# shellcheck disable=SC2016 # awk and jq programs
fm_json() {
  awk '
    function trim(s) { sub(/^[ \t]+/, "", s); sub(/[ \t\r]+$/, "", s); return s }
    function unq(s) {
      s = trim(s)
      if (s ~ /^".*"$/ || s ~ /^\047.*\047$/) s = substr(s, 2, length(s) - 2)
      return s
    }
    NR == 1 { if ($0 != "---") { print "X\tmissing"; done = 1; exit } infm = 1; next }
    $0 == "---" { print "Z\t" NR; done = 1; exit }
    {
      line = $0
      if (match(line, /^[A-Za-z_][A-Za-z0-9_]*:/)) {
        key = substr(line, 1, RLENGTH - 1); val = trim(substr(line, RLENGTH + 1)); cur = ""
        if (val == "") { print "E\t" key; cur = key; next }
        if (val ~ /^\[.*\]$/) {
          print "E\t" key
          n = split(substr(val, 2, length(val) - 2), a, ",")
          for (i = 1; i <= n; i++) { v = unq(a[i]); if (v != "") print "L\t" key "\t" v }
          next
        }
        print "S\t" key "\t" unq(val); next
      }
      if (cur != "" && match(line, /^[ \t]*-[ \t]+/)) { v = unq(substr(line, RLENGTH + 1)); if (v != "") print "L\t" cur "\t" v }
    }
    END { if (!done) print "X\tunterminated" }
  ' "$1" | jq -Rn '
    reduce (inputs | split("\t")) as $r ({_error: "none", _end: 0};
      if $r[0] == "S" then .[$r[1]] = $r[2]
      elif $r[0] == "E" then .[$r[1]] = []
      elif $r[0] == "L" then .[$r[1]] = ((.[$r[1]] // []) + [$r[2]])
      elif $r[0] == "Z" then ._end = ($r[1] | tonumber)
      elif $r[0] == "X" then ._error = $r[1]
      else . end)'
}

fm_json "$PLAN" > "$TMP/fm.json"
END_LINE="$(jq -r '._end' "$TMP/fm.json")"

# Body lines (after the front matter) for tasks and the root-test mention.
tail -n "+$((END_LINE + 1))" "$PLAN" > "$TMP/body"

# Tasks and steps. T<tab>line<tab>title ; R / N <tab>task-line ; M<tab>line<tab>text
# shellcheck disable=SC2016
awk -v off="$END_LINE" '
  { ln = NR + off }
  /^#{2,4}[ \t]+Task([^A-Za-z0-9_]|$)/ { cur = ln; t = $0; sub(/^#+[ \t]+/, "", t); print "T\t" ln "\t" t; next }
  /^#{1,6}[ \t]/ { cur = ""; next }
  /^[ \t]*[-*] \[[^]]{0,4}\]/ {
    s = $0; sub(/^[ \t]*[-*] \[/, "", s); box = s; sub(/\].*$/, "", box); rest = substr(s, length(box) + 2)
    if (rest ~ /^\(/) next
    if (box == " " || box == "x" || box == "X") { if (cur != "") print "R\t" cur }
    else if (box == "n/a") { if (cur != "") print "N\t" cur }
    else print "M\t" ln "\t" $0
  }
' "$TMP/body" > "$TMP/tasks.tsv"

# Halting lines (whole file, front matter included).
grep -nE '^[[:space:]]*([-*][[:space:]]+)?(GAP|DECISION):' "$PLAN" > "$TMP/halts.txt" || true

: > "$TMP/viol.ndjson"
viol() { jq -nc --arg r "$1" --arg d "$2" '{rule:$r, detail:$d}' >> "$TMP/viol.ndjson"; }

ERR="$(jq -r '._error' "$TMP/fm.json")"
case "$ERR" in
  missing) viol format "no front matter: the plan must start with a --- line" ;;
  unterminated) viol format "front matter is not closed by a --- line" ;;
esac
SLICE="$(jq -r '.slice // "" | if type == "array" then (.[0] // "") else . end' "$TMP/fm.json")"
[ "$ERR" != none ] || [ -n "$SLICE" ] || viol format "front matter has no slice id"

list() { jq -r --arg k "$1" '.[$k] // [] | if type == "array" then .[] else . end | select(. != "")' "$TMP/fm.json"; }

# Rule 1: root tests.
list root_test > "$TMP/roots"
if [ ! -s "$TMP/roots" ]; then
  viol 1 "no root_test: a slice must name a root test that drives the behaviour through a real entry point"
fi
while IFS= read -r rt; do
  if ! printf '%s\n' "$rt" | grep -qE '^Test[A-Za-z0-9_]*(/.*)?$'; then
    viol 1 "root_test is not a Go test name: $rt"
  elif ! grep -qF -- "$rt" "$TMP/body"; then
    viol 1 "root_test is not mentioned in any task: $rt"
  fi
done < "$TMP/roots"

# Rule 2: size and R3 areas.
TASKS="$(grep -c '^T' "$TMP/tasks.tsv" || true)"
if [ "$TASKS" -gt "$MAX_TASKS" ]; then
  viol 2 "$TASKS tasks: at most $MAX_TASKS per slice; split it"
fi
list scope_paths > "$TMP/scope"
TIER=null
R3=0
if [ ! -s "$TMP/scope" ]; then
  viol 2 "no scope_paths: a slice declares its fixed scope"
else
  jq -Rn '{paths: [inputs]}' "$TMP/scope" | sh "$HERE/risk.sh" > "$TMP/risk.json" || die "risk.sh failed on scope_paths"
  TIER="$(jq '.tier' "$TMP/risk.json")"
  R3="$(jq '.r3_areas' "$TMP/risk.json")"
  if [ "$R3" -gt 1 ]; then
    viol 2 "$R3 R3 areas ($(jq -r '.r3_area_names | join(", ")' "$TMP/risk.json")): at most one per slice"
  fi
fi

# Rule 3: producers first.
: > "$TMP/deps.json"
echo '{}' > "$TMP/depprod.json"
list depends_on > "$TMP/deps"
if [ -n "$PLANS_DIR" ] && [ -d "$PLANS_DIR" ]; then
  for f in "$PLANS_DIR"/*.md; do
    [ -f "$f" ] || continue
    [ "$f" -ef "$PLAN" ] && continue
    fm_json "$f" | jq -c '{slice: (.slice // ""), produces: (.produces // [] | if type == "array" then . else [.] end)}'
  done > "$TMP/others.ndjson"
else
  : > "$TMP/others.ndjson"
fi
while IFS= read -r d; do
  if [ "$d" = "$SLICE" ]; then viol 3 "slice depends on itself: $d"; continue; fi
  if [ -z "$(jq -c --arg d "$d" 'select(.slice == $d)' "$TMP/others.ndjson")" ]; then
    viol 3 "depends_on slice has no plan in plans_dir: $d"
  fi
done < "$TMP/deps"

# defined_on_base <name> <qualifier>: a definition of name on BASE_SHA.
defined_on_base() {
  [ -n "$BASE_SHA" ] || return 1
  n="$1"; q="$2"
  go_re="^func (\\([^)]*\\) )?${n}[[(]|^type $n([[:space:][]|$)|^(var|const) $n([[:space:]]|=)|^[[:blank:]]$n([[:blank:]][^=:]*)?[[:blank:]]*="
  ts_re="^export[[:space:]]+(default[[:space:]]+)?(async[[:space:]]+)?(function|const|let|var|class|interface|type|enum)[[:space:]]+$n([^A-Za-z0-9_\$]|\$)"
  {
    git -C "$WORK" grep -l -E -e "$go_re" "$BASE_SHA" -- '*.go' ':(exclude)*_test.go' 2>/dev/null || true
    if [ -z "$q" ]; then
      git -C "$WORK" grep -l -E -e "$ts_re" "$BASE_SHA" -- '*.ts' '*.tsx' '*.js' '*.mjs' 2>/dev/null || true
    fi
  } | sed "s|^$BASE_SHA:||" > "$TMP/defs"
  [ -s "$TMP/defs" ] || return 1
  [ -n "$q" ] || return 0
  while IFS= read -r p; do
    dir="$(dirname "$p")"
    [ "$(basename "$dir")" = "$q" ] && return 0
  done < "$TMP/defs"
  return 1
}

: > "$TMP/resolved.ndjson"
list produces > "$TMP/own"
list consumes > "$TMP/consumes"
while IFS= read -r c; do
  case "$c" in
    *.*) q="${c%.*}"; n="${c##*.}" ;;
    *) q=""; n="$c" ;;
  esac
  if ! printf '%s\n' "$n" | grep -qE '^[A-Za-z_][A-Za-z0-9_]*$' || { [ -n "$q" ] && ! printf '%s\n' "$q" | grep -qE '^[A-Za-z_][A-Za-z0-9_]*$'; }; then
    viol 3 "consumed name is not an identifier or pkg.Identifier: $c"
    continue
  fi
  via=""
  if grep -qxF -- "$c" "$TMP/own" || grep -qxF -- "$n" "$TMP/own"; then
    via=own
  else
    while IFS= read -r d; do
      [ "$d" != "$SLICE" ] || continue
      if jq -e --arg d "$d" --arg c "$c" --arg n "$n" 'select(.slice == $d) | .produces | index($c) != null or index($n) != null' "$TMP/others.ndjson" 2>/dev/null | grep -q true; then
        via="dep:$d"; break
      fi
    done < "$TMP/deps"
  fi
  if [ -z "$via" ] && defined_on_base "$n" "$q"; then via=base; fi
  if [ -z "$via" ]; then
    if [ -z "$BASE_SHA" ]; then
      viol 3 "unresolved producer: $c is not produced by this slice or a depends_on slice, and no work_dir/base_sha was given to look it up on base"
    else
      viol 3 "unresolved producer: $c is not on base and no depends_on slice produces it"
    fi
  else
    jq -nc --arg n "$c" --arg v "$via" '{name:$n, via:$v}' >> "$TMP/resolved.ndjson"
  fi
done < "$TMP/consumes"

# Rule 4: real steps.
[ "$TASKS" -gt 0 ] || viol 4 "no tasks: a slice plan needs '## Task' sections with '- [ ]' steps"
jq -Rn '
  [inputs | split("\t")] as $rows
  | [$rows[] | select(.[0] == "T") | {line: (.[1] | tonumber), title: .[2]}] as $ts
  | $ts | map(. as $t | . + {
      real_steps: ([$rows[] | select(.[0] == "R" and (.[1] | tonumber) == $t.line)] | length),
      na_steps: ([$rows[] | select(.[0] == "N" and (.[1] | tonumber) == $t.line)] | length)})' \
  "$TMP/tasks.tsv" > "$TMP/tasks.json"
jq -r '.[] | select(.real_steps == 0) | "task at line \(.line) has no real \"- [ ]\" step: \(.title)"' "$TMP/tasks.json" |
  while IFS= read -r m; do viol 4 "$m"; done
grep '^M' "$TMP/tasks.tsv" | cut -f2 | while IFS= read -r l; do
  viol 4 "malformed checkbox at line $l: use \"- [ ]\", \"- [x]\" or \"- [n/a]\""
done

# Rule 5 and the summary.
jq -Rn '[inputs | capture("^(?<line>[0-9]+):(?<text>.*)$") | {line: (.line | tonumber), text,
          kind: (.text | capture("(?<k>GAP|DECISION):").k)}]' "$TMP/halts.txt" > "$TMP/halts.json"

jq -n --slurpfile fm "$TMP/fm.json" --slurpfile v "$TMP/viol.ndjson" --slurpfile r "$TMP/resolved.ndjson" \
  --slurpfile tasks "$TMP/tasks.json" --slurpfile h "$TMP/halts.json" \
  --arg slice "$SLICE" --argjson tier "$TIER" --argjson r3 "$R3" --argjson n "$TASKS" '
  def l($k): $fm[0][$k] // [] | if type == "array" then . else [.] end;
  { verdict: (if ($h[0] | length) > 0 then "halt" elif ($v | length) > 0 then "reject" else "pass" end),
    slice: $slice,
    depends_on: l("depends_on"),
    root_tests: l("root_test"),
    scope_paths: l("scope_paths"),
    tier: $tier,
    r3_areas: $r3,
    task_count: $n,
    tasks: $tasks[0],
    consumes_resolved: $r,
    violations: $v,
    halts: $h[0] }'
