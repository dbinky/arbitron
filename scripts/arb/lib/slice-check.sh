#!/bin/sh
# slice-check.sh: deterministic checker for one ARB slice plan (design §7).
#
#   slice-check.sh --init-key <key>
#
# --init-key names the init node's output in the variable snapshot. It is
# TRUSTED (trust.sh): names and scope are looked up on its base_sha, in the
# trusted repo (the work tree's HEAD fetched into it), never in the work
# tree. A git failure there is an error (exit 1), never an empty answer.
#
# stdin (one JSON object; untrusted apart from the init output):
#   plan_file   absolute path of the slice plan (required). It is read ONCE,
#               into a private copy; every rule and the record use that copy.
#   plans_dir   absolute directory holding the epic's other slice plans
#               (*.md, found by their front-matter slice id); needed to read
#               the producers of depends_on slices
#   max_tasks   task limit (default 8)
# work_dir and base_sha on stdin are ignored.
#
# RECORD. The copy and this verdict are written under the trusted root:
#   evidence/<run_id>/plan/<sha256>.md     the bytes checked (written once)
#   evidence/<run_id>/plan/<sha256>.json   this output plus run_id, base_sha
# gates.sh and tamper-gate.sh trust a plan only through that record, by the
# plan_sha256 a slice object names, and only with verdict pass.
#
# stdout (one JSON object):
#   verdict      pass | reject | halt. halt (rule 5) wins over reject.
#   slice, depends_on, scope_paths, tier, r3_areas, r3_area_names, task_count,
#   root_tests         [{dir, name}]: each root test bound to its package dir
#   entry_point        the real entry point the root test drives
#   plan_file, plan_hash, plan_sha256   the plan checked, its git blob id
#                      and the SHA-256 that names its record
#   tasks              [{title, line, real_steps, na_steps}]
#   consumes_resolved  [{name, via}] via = own | dep:<slice> | base
#   violations         [{rule, detail}] rule = 1..4 or "format"
#   halts              [{line, kind, text}]
#   test_defect, test_file   a test-defect plan and its bound test file
#   race               boolean, default false: front-matter "race: true" or
#                      "race: false" (bare, once), only with a Go test_defect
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
#   root_test: adapter/runner:TestDispatch_Root   <package dir>:<TestName>,
#                                        one or a list (rule 1)
#   entry_point: Dispatcher              the real entry point it drives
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
#   1 vertical: at least one root test, each <package dir>:<TestName> with
#     the dir inside scope_paths, each named whole in a real step line of a
#     task ("- [ ]"/"- [x]" under a "## Task" heading; prose, headings and
#     steps outside a task do not count); exactly one
#     entry_point, produced by this slice or a dependency or defined on base.
#   2 small: at most max_tasks tasks; scope_paths present (and, for a plan
#     kept in the work tree, covering the plan's own path); at most one R3
#     area among everything the scope MAY reach (risk.sh scope mode: broad
#     prefixes are expanded, and files already under them on base count).
#   3 producers first: every consumed name is in produces, in the produces of
#     a depends_on slice, or defined (not just mentioned) on the init base in a
#     non-test Go file or an exported TS/JS declaration. "pkg.Name" must be
#     defined in a directory named pkg. Every depends_on slice needs a plan;
#     a slice may not depend on itself.
#   4 real steps: at least one task, every task has at least one "- [ ]" or
#     "- [x]" step, and no malformed checkbox ("- [N/A]", "- [-]", ...).
#   format: front matter present and closed, a slice id, at most 2 MiB, no
#     NUL byte.
#   5 gaps halt: a line that starts (after spaces and an optional "-"/"*"
#     bullet) with "GAP:" or "DECISION:" halts this slice. "NOTE:" never does.
# shellcheck disable=SC2153 # TREPO, INIT_* and ARB_* are set by trust.sh
set -eu

die() { echo "slice-check: $*" >&2; exit 2; }
fail() { echo "slice-check: $*" >&2; exit 1; }
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=/dev/null # trust.sh, a sibling; checked on its own
. "$HERE/trust.sh"

INIT_KEY=""
while [ $# -gt 0 ]; do
  case "$1" in
    --init-key) [ $# -ge 2 ] || die "--init-key needs a key"; INIT_KEY="$2"; shift ;;
    *) die "unknown argument: $1" ;;
  esac
  shift
done
[ -n "$INIT_KEY" ] || die "--init-key not given"

IN="$(cat)"
printf '%s' "$IN" | jq -e 'type == "object"' >/dev/null 2>&1 || die "stdin is not a JSON object"
get() { printf '%s' "$IN" | jq -r --arg k "$1" '.[$k] // "" | tostring'; }

# Validated as the JSON value first: shell extraction would strip a trailing
# newline or drop a NUL, and plan-progress.sh refuses any control character.
printf '%s' "$IN" | jq -e '(.plan_file // "") | type == "string" and (explode | all(. >= 32 and . != 127))' >/dev/null 2>&1 ||
  die "plan_file must be a string without control characters"
PLAN="$(get plan_file)"
PLANS_DIR="$(get plans_dir)"
MAX_TASKS="$(get max_tasks)"
[ -n "$MAX_TASKS" ] || MAX_TASKS=8
case "$MAX_TASKS" in ''|*[!0-9]*) die "max_tasks must be a non-negative integer" ;; esac

[ -n "$PLAN" ] || die "plan_file not set"
case "$PLAN" in /*) ;; *) die "plan_file must be absolute: $PLAN" ;; esac
# Recorded verbatim and later matched against the work tree by plan-progress.sh:
# one spelling per file, so no "." or ".." component and no empty one.
case "$PLAN/" in */./*|*/../*|*//*) die "plan_file must be a normalised path: $PLAN" ;; esac
[ -f "$PLAN" ] && [ -r "$PLAN" ] || die "plan_file not readable: $PLAN"
if [ -n "$PLANS_DIR" ]; then
  case "$PLANS_DIR" in /*) ;; *) die "plans_dir must be absolute" ;; esac
fi

arb_trusted_root || die "$ARB_ERR"
arb_load_init "$IN" "$INIT_KEY" || die "$ARB_ERR"

TMP="$(mktemp -d)"
trap 'trap "" HUP INT TERM; rm -rf "$TMP"' EXIT
trap 'exit 1' HUP INT TERM

# The one read of the plan: every rule below and the record use this copy.
cp "$PLAN" "$TMP/plan.md" || die "plan_file not readable: $PLAN"
PLAN_SHA="$(arb_sha256 < "$TMP/plan.md")" || fail "cannot hash the plan"

arb_sync || fail "$ARB_ERR"
BASE_SHA="$(tg rev-parse --verify -q "$INIT_BASE^{commit}")" || die "the init base_sha is not a commit: $INIT_BASE"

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
      # A key declared twice keeps only its last value: listed under "-dup"
      # (no front-matter key can start with "-", so a plan cannot write it),
      # so a check can refuse what it would otherwise silently drop.
      if $r[0] == "S" then (if has($r[1]) then .["-dup"] += [$r[1]] else . end) | .[$r[1]] = $r[2]
      elif $r[0] == "E" then (if has($r[1]) then .["-dup"] += [$r[1]] else . end) | .[$r[1]] = []
      elif $r[0] == "L" then .[$r[1]] = ((.[$r[1]] // []) + [$r[2]])
      elif $r[0] == "Z" then ._end = ($r[1] | tonumber)
      elif $r[0] == "X" then ._error = $r[1]
      else . end)'
}

fm_json "$TMP/plan.md" > "$TMP/fm.json"
END_LINE="$(jq -r '._end' "$TMP/fm.json")"

# Body lines (after the front matter) for tasks and the root-test mention.
tail -n "+$((END_LINE + 1))" "$TMP/plan.md" > "$TMP/body"

# Tasks and steps. T<tab>line<tab>title ; R / N <tab>task-line ; M<tab>line<tab>text
# S<tab>text for each real step inside a task (where a root test may be named)
# shellcheck disable=SC2016
awk -v off="$END_LINE" '
  { ln = NR + off }
  /^#{2,4}[ \t]+Task([^A-Za-z0-9_]|$)/ { cur = ln; t = $0; sub(/^#+[ \t]+/, "", t); print "T\t" ln "\t" t; next }
  /^#{1,6}[ \t]/ { cur = ""; next }
  /^[ \t]*[-*] \[[^]]{0,4}\]/ {
    s = $0; sub(/^[ \t]*[-*] \[/, "", s); box = s; sub(/\].*$/, "", box); rest = substr(s, length(box) + 2)
    if (rest ~ /^\(/) next
    if (box == " " || box == "x" || box == "X") { if (cur != "") { print "R\t" cur; print "S\t" $0 } }
    else if (box == "n/a") { if (cur != "") print "N\t" cur }
    else print "M\t" ln "\t" $0
  }
' "$TMP/body" > "$TMP/tasks.tsv"

# Halting lines (whole file, front matter included).
grep -nE '^[[:space:]]*([-*][[:space:]]+)?(GAP|DECISION):' "$TMP/plan.md" > "$TMP/halts.txt" || true

: > "$TMP/viol.ndjson"
# A detail is cut to 500 bytes by the printf builtin before it becomes a jq
# argument: a long heading must never exceed the argument size limit (E2BIG).
viol() { _vd="$(printf '%.500s' "$2")"; jq -nc --arg r "$1" --arg d "$_vd" '{rule:$r, detail:$d}' >> "$TMP/viol.ndjson"; }

# The byte policy plan-progress.sh enforces on every later read: a plan over
# 2 MiB, or one holding a NUL, is never approved.
[ "$(wc -c < "$TMP/plan.md")" -le 2097152 ] || viol format "the plan is over 2 MiB"
[ "$(tr -d '\000' < "$TMP/plan.md" | wc -c)" -eq "$(wc -c < "$TMP/plan.md")" ] ||
  viol format "the plan holds a NUL byte"

# A record is keyed by content: the same bytes approved at a second path in
# this run would rebind the first slice's record to the second file.
_prev="$TR/evidence/$INIT_RUN/plan/$PLAN_SHA.json"
CONFLICT=""
# Only an approval reserves a path: a reject or halt at one path never
# blocks the same bytes at another.
if [ -f "$_prev" ] && jq -e --arg p "$PLAN" '.verdict == "pass" and .plan_file != $p' "$_prev" >/dev/null 2>&1; then
  CONFLICT=1
  viol format "the same plan bytes are already recorded in this run for another plan_file; make each slice plan distinct"
fi

ERR="$(jq -r '._error' "$TMP/fm.json")"
case "$ERR" in
  missing) viol format "no front matter: the plan must start with a --- line" ;;
  unterminated) viol format "front matter is not closed by a --- line" ;;
esac
SLICE="$(jq -r '.slice // "" | if type == "array" then (.[0] // "") else . end' "$TMP/fm.json")"
[ "$ERR" != none ] || [ -n "$SLICE" ] || viol format "front matter has no slice id"
# A second root_test line would replace the first unseen (decision 0066: a
# test-defect plan binds exactly one root test).
if jq -e '(.["-dup"] // []) | index("root_test")' "$TMP/fm.json" >/dev/null 2>&1; then
  viol format "root_test is declared more than once in the front matter"
fi

list() { jq -r --arg k "$1" '.[$k] // [] | if type == "array" then .[] else . end | select(. != "")' "$TMP/fm.json"; }

list scope_paths > "$TMP/scope"

# in_scope <path>: under one of scope_paths ("dir/" or "dir" covers dir).
in_scope() {
  while IFS= read -r s; do
    s="${s#./}"
    case "$s" in */) case "$1/" in "$s"*) return 0 ;; esac ;;
      *) [ "$1" = "$s" ] && return 0; case "$1/" in "$s"/*) return 0 ;; esac ;;
    esac
  done < "$TMP/scope"
  return 1
}

# file_in_scope <file>: the tamper gate's own test for a changed file: under a
# "dir/" entry by prefix, or equal to (or under) an entry without a slash.
file_in_scope() {
  while IFS= read -r s; do
    s="${s#./}"
    case "$s" in
      */) case "$1" in "$s"?*) return 0 ;; esac ;;
      *) [ "$1" = "$s" ] && return 0; case "$1" in "$s"/*) return 0 ;; esac ;;
    esac
  done < "$TMP/scope"
  return 1
}

# A plan kept in the work tree is ticked there by the doers (plan-progress.sh),
# so its own path must be in scope: otherwise every tick is an out-of-scope
# change and the tamper gate voids the pass.
case "$PLAN" in
  "$INIT_WORK"/?*)
    if [ -s "$TMP/scope" ] && ! file_in_scope "${PLAN#"$INIT_WORK"/}"; then
      viol 2 "the plan is in the work tree but outside scope_paths; add ${PLAN#"$INIT_WORK"/} to scope_paths"
    fi ;;
esac

# Rule 1: root tests, each <package dir>:<TestName>, named whole in a real
# step (not prose, not a heading), its package inside scope_paths.
list root_test > "$TMP/roots"
: > "$TMP/roots.ok"
if [ ! -s "$TMP/roots" ]; then
  viol 1 "no root_test: a slice must name a root test that drives the behaviour through a real entry point"
fi
sed -n 's/^S	//p' "$TMP/tasks.tsv" > "$TMP/steps"
BATS_ROOTS=0
while IFS= read -r rt; do
  # A bats root test (decision 0120) is <suite>.bats:<exact test name>, its
  # suite one the scripts gate runs: tests/arb/<file>.bats or
  # samples/**/<file>_test.bats. The name is split off at the first ".bats:".
  rt_dir=""; rt_name=""; rt_kind=go
  if printf '%s\n' "$rt" | grep -qE '^(tests/arb/[A-Za-z0-9_.-]+[.]bats|samples/([A-Za-z0-9_.-]+/)*[A-Za-z0-9_.-]+_test[.]bats):.*[^[:space:]]'; then
    rt_dir="${rt%%.bats:*}.bats"; rt_name="${rt#*.bats:}"
    # A plain ASCII title: no quote, backslash, "$" or backtick (bats would
    # show an escaped title differently from its source), no edge blanks,
    # nothing outside printable ASCII (so the test_* function bats makes for
    # it is a name the wiring gate's ASCII rule can see).
    if printf '%s\n' "$rt_dir" | grep -qE '(^|/)\.{1,2}(/|$)' || printf '%s' "$rt_name" | LC_ALL=C grep -q '[[:cntrl:]"\\$`'"'"']' ||
       printf '%s\n' "$rt_name" | grep -qE '^[[:blank:]]|[[:blank:]]$' ||
       printf '%s' "$rt_name" | LC_ALL=C grep -q '[^ -~]'; then
      rt_dir=""
    else
      BATS_ROOTS=$((BATS_ROOTS + 1)); rt_kind=bats
    fi
  elif printf '%s\n' "$rt" | grep -qE '^[A-Za-z0-9_.-]+(/[A-Za-z0-9_.-]+)*:Test[A-Za-z0-9_]*$' &&
       ! printf '%s\n' "${rt%%:*}" | grep -qE '(^|/)\.{1,2}(/|$)'; then
    rt_dir="${rt%%:*}"; rt_name="${rt#*:}"
  fi
  if [ -z "$rt_dir" ]; then
    viol 1 "root_test must be <package dir>:<TestName> (for example adapter/runner:TestDispatch_Root) or tests/arb/<file>.bats:<test name>: $rt"
    continue
  fi
  printf '%s\t%s\t%s\n' "$rt_dir" "$rt_name" "$rt_kind" >> "$TMP/roots.ok"
  # A bats suite is a file: covered as the tamper gate covers a changed file.
  if [ -s "$TMP/scope" ] && { { [ "$rt_kind" = bats ] && ! file_in_scope "$rt_dir"; } ||
                               { [ "$rt_kind" = go ] && ! in_scope "$rt_dir"; }; }; then
    viol 1 "root_test package is outside scope_paths: $rt"
  fi
  # Strings reach awk through ENVIRON (-v would expand escapes). A bats name
  # may hold spaces, so its mention must end the step or close a quote.
  if ! ARB_RT="$rt" ARB_K="$rt_kind" awk '
      function idc(c) { return c ~ /[A-Za-z0-9_\/.:-]/ }
      { s = $0; n = ENVIRON["ARB_RT"]
        while ((i = index(s, n)) > 0) {
          before = (i == 1) ? "" : substr(s, i - 1, 1); after = substr(s, i + length(n), 1)
          if (ENVIRON["ARB_K"] == "bats") end = (after == "" || (after == "`" && before == "`"))
          else end = !idc(after)
          if (!idc(before) && end) { found = 1; exit }
          s = substr(s, i + 1)
        } }
      END { exit found ? 0 : 1 }' "$TMP/steps"; then
    viol 1 "root_test is not named in any task step: $rt"
  fi
done < "$TMP/roots"

# bats_declares <suite> <title>: <suite> is a regular file at the base with
# exactly one "@test" declaration of the literal <title>, however it is spaced
# or quoted. A comment or a longer title is not one. Nothing is executed.
bats_declares() {
  _td_ls="$(tg ls-tree "$BASE_SHA" -- "$1" 2>/dev/null)" || fail "cannot read $1 on $BASE_SHA"
  case "$_td_ls" in
    "100644 blob "*|"100755 blob "*) ;;
    *) return 1 ;;
  esac
  tg cat-file blob "$BASE_SHA:$1" > "$TMP/td.suite" || fail "cannot read $1 on $BASE_SHA"
  ARB_N="$2" awk '
    BEGIN { n = ENVIRON["ARB_N"]; form[1] = "\"" n "\""; form[2] = "\047" n "\047"; form[3] = n }
    sub(/^[ \t]*@test/, "") {
      spaced = sub(/^[ \t]+/, "")
      for (i = 1; i <= 3; i++) {
        if (index($0, form[i]) != 1) continue
        rest = substr($0, length(form[i]) + 1)
        if (i < 3 ? rest ~ /^[ \t]*[{]/ : spaced && rest ~ /^[ \t]+[{]/) { count++; break }
      }
    }
    END { exit count == 1 ? 0 : 1 }' "$TMP/td.suite"
}

# test_defect (decision 0066): the bare word true, read from the raw front
# matter (fm_json strips quotes and flattens lists). Such a plan names one
# root test, whose file is the only one the fix may change, bound here once
# from the trusted base: a top-level Go test in a package of the base's
# module, defined in exactly one _test.go file directly in that package; or
# (decision 0203) tests/arb/<file>.bats:<title>, a regular file holding
# exactly one "@test" declaration of that title. Its body is not checked
# here: the fix may be what makes it a plain block.
TEST_DEFECT=false; TEST_FILE=""
awk 'NR == 1 { next } $0 == "---" { exit } /^test_defect[ \t]*:/' "$TMP/plan.md" > "$TMP/td"
if [ -s "$TMP/td" ]; then
  if [ "$(wc -l < "$TMP/td")" -eq 1 ] && grep -qxE 'test_defect:[[:blank:]]+true[[:blank:]]*' "$TMP/td"; then
    TEST_DEFECT=true
  else
    viol 1 "test_defect must be true (the bare word, once) when present"
  fi
fi
if [ "$TEST_DEFECT" = true ]; then
  if [ "$(grep -c . "$TMP/roots")" -ne 1 ]; then
    viol 1 "test_defect plans name exactly one root_test"
  elif [ -s "$TMP/roots.ok" ] && [ "$BATS_ROOTS" -gt 0 ]; then
    td_dir="$(cut -f1 "$TMP/roots.ok")"; td_name="$(cut -f2 "$TMP/roots.ok")"
    case "$td_dir" in
      tests/arb/*)
        if bats_declares "$td_dir" "$td_name"; then TEST_FILE="$td_dir"
        else viol 1 "test_defect bats root_test must be declared exactly once in a regular file at the base: $td_dir"; fi ;;
      *) viol 1 "test_defect bats root_test must be in tests/arb/: $td_dir" ;;
    esac
  elif [ -s "$TMP/roots.ok" ]; then
    td_dir="$(cut -f1 "$TMP/roots.ok")"; td_name="$(cut -f2 "$TMP/roots.ok")"
    td_re="$(printf '%s' "$td_dir" | sed 's/[.]/[.]/g')"
    td_mod=true
    tg cat-file -e "$BASE_SHA:go.mod" 2>/dev/null || td_mod=false
    tg ls-tree --name-only "$BASE_SHA" -- "$td_dir/" 2>/dev/null | grep -qE "^$td_re/[^/]+\.go\$" || td_mod=false
    p="$td_dir"
    while [ "$td_mod" = true ] && [ -n "$p" ] && [ "$p" != . ]; do
      ! tg cat-file -e "$BASE_SHA:$p/go.mod" 2>/dev/null || td_mod=false
      case "$p" in */*) p="${p%/*}" ;; *) p="" ;; esac
    done
    if [ "$td_mod" != true ]; then
      viol 1 "test_defect root_test is not a package of the module at the base: $td_dir"
    else
      tg grep -l -E -e "^func $td_name\(" "$BASE_SHA" -- "$td_dir/*_test.go" 2>/dev/null |
        sed "s|^$BASE_SHA:||" | grep -E "^$td_re/[^/]+_test\.go\$" > "$TMP/td.files" || true
      if [ "$(grep -c . "$TMP/td.files")" -ne 1 ]; then
        viol 1 "test_defect root_test must be defined in exactly one _test.go file directly in $td_dir"
      else
        TEST_FILE="$(cat "$TMP/td.files")"
      fi
    fi
  fi
fi

# race (decision 0172): an optional bare boolean, read raw like test_defect,
# and accepted only beside a valid test_defect: true.
RACE=false
awk 'NR == 1 { next } $0 == "---" { exit } /^race[ \t]*:/' "$TMP/plan.md" > "$TMP/race"
if [ -s "$TMP/race" ]; then
  if [ "$TEST_DEFECT" = true ] && [ "$BATS_ROOTS" -gt 0 ]; then
    viol 1 "race is a Go-only declaration: a bats test_defect plan takes none"
  elif [ "$(wc -l < "$TMP/race")" -eq 1 ] && grep -qxE 'race:[[:blank:]]+(true|false)[[:blank:]]*' "$TMP/race"; then
    [ "$TEST_DEFECT" = true ] || viol 1 "race requires a valid test_defect: true"
    ! grep -q true "$TMP/race" || RACE=true
  else
    viol 1 "race must be a bare boolean (true or false, once) when present"
  fi
fi

# Rule 2: size and R3 areas.
TASKS="$(grep -c '^T' "$TMP/tasks.tsv" || true)"
if [ "$TASKS" -gt "$MAX_TASKS" ]; then
  viol 2 "$TASKS tasks: at most $MAX_TASKS per slice; split it"
fi
TIER=null
R3=0
echo '{}' > "$TMP/risk.json"
if [ ! -s "$TMP/scope" ]; then
  viol 2 "no scope_paths: a slice declares its fixed scope"
else
  # Classify what the scope MAY reach (prefixes expanded), plus the files
  # already under it on base.
  : > "$TMP/scope.files"
  while IFS= read -r s; do
    tg ls-tree -r --name-only "$BASE_SHA" -- "${s#./}" >> "$TMP/scope.files" 2>"$TMP/ls.err" ||
      fail "cannot list $s on $BASE_SHA: $(head -n 1 "$TMP/ls.err")"
  done < "$TMP/scope"
  jq -n --rawfile s "$TMP/scope" --rawfile f "$TMP/scope.files" \
    '{scope: ($s | split("\n") | map(select(. != ""))), files: ($f | split("\n") | map(select(. != "")))}' |
    sh "$HERE/risk.sh" > "$TMP/risk.json" || die "risk.sh failed on scope_paths"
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
    [ "$(realpath "$f")" = "$(realpath "$PLAN")" ] && continue   # the plan itself (POSIX sh has no -ef)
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
  n="$1"; q="$2"
  go_re="^func (\\([^)]*\\) )?${n}[[(]|^type $n([[:space:][]|$)|^(var|const) $n([[:space:]]|=)|^[[:blank:]]$n([[:blank:]][^=:]*)?[[:blank:]]*="
  ts_re="^export[[:space:]]+(default[[:space:]]+)?(async[[:space:]]+)?(function|const|let|var|class|interface|type|enum)[[:space:]]+$n([^A-Za-z0-9_\$]|\$)"
  # git grep: 0 found, 1 none, anything else an error (fails the check).
  _grc=0
  tg grep -l -E -e "$go_re" "$BASE_SHA" -- '*.go' ':(exclude)*_test.go' > "$TMP/defs.raw" 2>"$TMP/grep.err" || _grc=$?
  [ "$_grc" -le 1 ] || { echo "slice-check: git grep failed on $BASE_SHA: $(head -n 1 "$TMP/grep.err")" >&2; return 2; }
  if [ -z "$q" ]; then
    _grc=0
    tg grep -l -E -e "$ts_re" "$BASE_SHA" -- '*.ts' '*.tsx' '*.js' '*.mjs' >> "$TMP/defs.raw" 2>"$TMP/grep.err" || _grc=$?
    [ "$_grc" -le 1 ] || { echo "slice-check: git grep failed on $BASE_SHA: $(head -n 1 "$TMP/grep.err")" >&2; return 2; }
  fi
  sed "s|^$BASE_SHA:||" "$TMP/defs.raw" > "$TMP/defs"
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
  if [ -z "$via" ]; then
    _rc=0; defined_on_base "$n" "$q" || _rc=$?
    [ "$_rc" -le 1 ] || exit 1
    [ "$_rc" -ne 0 ] || via=base
  fi
  if [ -z "$via" ]; then
    viol 3 "unresolved producer: $c is not on base and no depends_on slice produces it"
  else
    jq -nc --arg n "$c" --arg v "$via" '{name:$n, via:$v}' >> "$TMP/resolved.ndjson"
  fi
done < "$TMP/consumes"

# Rule 1 (continued): exactly one entry_point, the real entry point the root
# test drives; produced here or by a dependency, or defined on base.
list entry_point > "$TMP/entry"
ENTRY=""
if [ ! -s "$TMP/entry" ]; then
  viol 1 "no entry_point: name the real entry point (Name or pkg.Name) the root test drives"
elif [ "$(wc -l < "$TMP/entry")" -gt 1 ]; then
  viol 1 "more than one entry_point: name exactly one"
else
  ENTRY="$(cat "$TMP/entry")"
fi
# A path entry point (decision 0116): a clean relative repository path with a
# slash, inside scope_paths; base need not hold it (the slice may create it).
ENTRY_KIND=name
case "$ENTRY" in */*) ENTRY_KIND=path ;; esac
if [ -n "$ENTRY" ] && [ "$ENTRY_KIND" = path ]; then
  if [ "$(grep -c . "$TMP/roots")" -gt "$BATS_ROOTS" ]; then
    viol 1 "a path entry_point needs bats root tests only (decision 0120): a Go root test drives a Name or pkg.Name"
  fi
  if ! printf '%s\n' "$ENTRY" | grep -qE '^[A-Za-z0-9_.-]+(/[A-Za-z0-9_.-]+)+$' ||
     printf '%s\n' "$ENTRY" | grep -qE '(^|/)\.{1,2}(/|$)'; then
    viol 1 "entry_point is not a clean relative path (no . or .. component, no leading or trailing slash): $ENTRY"
  elif [ -s "$TMP/scope" ] && ! file_in_scope "$ENTRY"; then
    viol 1 "entry_point path is outside scope_paths: $ENTRY"
  fi
elif [ -n "$ENTRY" ] && [ "$BATS_ROOTS" -gt 0 ]; then
  viol 1 "a bats root test needs a path entry_point (the script or file it runs): $ENTRY"
elif [ -n "$ENTRY" ]; then
  case "$ENTRY" in *.*) q="${ENTRY%.*}"; n="${ENTRY##*.}" ;; *) q=""; n="$ENTRY" ;; esac
  if ! printf '%s\n' "$n" | grep -qE '^[A-Za-z_][A-Za-z0-9_]*$' || { [ -n "$q" ] && ! printf '%s\n' "$q" | grep -qE '^[A-Za-z_][A-Za-z0-9_]*$'; }; then
    viol 1 "entry_point is not an identifier or pkg.Identifier: $ENTRY"
  elif ! grep -qxF -- "$ENTRY" "$TMP/own" && ! grep -qxF -- "$n" "$TMP/own" &&
       ! jq -e --arg c "$ENTRY" --arg n "$n" 'select(.produces | index($c) != null or index($n) != null)' "$TMP/others.ndjson" 2>/dev/null | grep -q .; then
    _rc=0; defined_on_base "$n" "$q" || _rc=$?
    [ "$_rc" -le 1 ] || exit 1
    [ "$_rc" -eq 0 ] || viol 1 "entry_point is not produced by this slice or a dependency, nor defined on base: $ENTRY"
  fi
fi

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
  --arg slice "$SLICE" --argjson tier "$TIER" --argjson r3 "$R3" --argjson n "$TASKS" \
  --rawfile roots "$TMP/roots.ok" --arg entry "$ENTRY" --arg ek "$ENTRY_KIND" --arg plan "$PLAN" --arg ph "$(git hash-object -- "$TMP/plan.md")" \
  --arg psha "$PLAN_SHA" --slurpfile risk "$TMP/risk.json" \
  --argjson td "$TEST_DEFECT" --arg tf "$TEST_FILE" --argjson race "$RACE" '
  def l($k): $fm[0][$k] // [] | if type == "array" then . else [.] end;
  { verdict: (if ($h[0] | length) > 0 then "halt" elif ($v | length) > 0 then "reject" else "pass" end),
    slice: $slice,
    depends_on: l("depends_on"),
    root_tests: ($roots | split("\n") | map(select(. != "") | split("\t")
                  | {dir: .[0], name: .[1]} + (if .[2] == "bats" then {kind: "bats"} else {} end))),
    entry_point: (if $entry == "" then null else $entry end),
    entry_kind: (if $entry == "" then null else $ek end),
    plan_file: $plan,
    plan_hash: $ph,
    plan_sha256: $psha,
    r3_area_names: ($risk[0].r3_area_names // []),
    scope_paths: l("scope_paths"),
    tier: $tier,
    r3_areas: $r3,
    task_count: $n,
    tasks: $tasks[0],
    consumes_resolved: $r,
    violations: $v,
    halts: $h[0],
    test_defect: $td,
    race: $race }
  + {test_file: (if $td then $tf else "" end)}' > "$TMP/out.json"

# The record (trust.sh): the copy once, then this verdict beside it.
PREC="$TR/evidence/$INIT_RUN/plan"
mkdir -p "$PREC" || fail "cannot create $PREC"
if [ -f "$PREC/$PLAN_SHA.md" ]; then
  [ "$(arb_sha256 < "$PREC/$PLAN_SHA.md")" = "$PLAN_SHA" ] || fail "the recorded copy of $PLAN_SHA is corrupt"
else
  cp "$TMP/plan.md" "$PREC/$PLAN_SHA.md.tmp.$$" && mv -f "$PREC/$PLAN_SHA.md.tmp.$$" "$PREC/$PLAN_SHA.md" ||
    fail "cannot record the plan copy"
fi
# A conflicting plan (above) leaves the other slice's record untouched.
[ -z "$CONFLICT" ] || { cat "$TMP/out.json"; exit 0; }
jq --arg run "$INIT_RUN" --arg b "$BASE_SHA" --arg at "$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
  '. + {run_id: $run, base_sha: $b, recorded_at: $at}' "$TMP/out.json" > "$PREC/$PLAN_SHA.json.tmp.$$" &&
  mv -f "$PREC/$PLAN_SHA.json.tmp.$$" "$PREC/$PLAN_SHA.json" || fail "cannot record the verdict"
cat "$TMP/out.json"
