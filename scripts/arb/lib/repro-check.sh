#!/bin/sh
# repro-check.sh: ARB-fix's "reproducing test first" rule (ARB design §9): the
# plan's root test must fail on the branch before the fix, and the fix must
# leave the reproducing test as it was.
#
#   repro-check.sh --init-key <key> --slice-key <key> red
#   repro-check.sh --init-key <key> --slice-key <key> --red-key <key> kept
#
# TRUSTED (trust.sh): the init output at --init-key, the approved plan record
# the slice object at --slice-key names (its root_tests), the gate evidence
# gates.sh wrote for the commit, and this script's own red records. Everything
# else on stdin is ignored, so a doer cannot claim a reproduction.
#
# RED judges the work tree's HEAD, fetched into the trusted repo (the work tree
# must be clean, and the init base must still be the merge-base of HEAD and the
# target). It needs gates.sh's summary for HEAD (run with at least build and
# go-tests): <trusted root>/evidence/<run_id>/<HEAD>/summary.json, for this
# run and base, from the gate container. HEAD is red when:
#   - base..HEAD changes something, and only test files: *_test.go, or a
#     path with a testdata/ directory;
#   - the build gate passed (a test that does not compile reproduces nothing);
#   - the go-tests gate failed, and every root test of the plan
#     ("<module>/<dir> <Name>", the module read from go.mod at HEAD) is in
#     the summary's new_failures.
# A red verdict is recorded at <trusted root>/evidence/<run_id>/repro/<HEAD>.json.
# stdout: {verdict: red|not_red, red_sha, base_sha, root_tests, files,
#   non_test_files, reasons}. reasons: no_change, non_test_change,
#   build_not_passing, go_tests_not_failing, root_test_not_failing.
#
# KEPT judges HEAD against the red commit the node at --red-key names
# (red_sha), which counts only through its red record. HEAD is kept when it
# descends from the red commit and no file the red commit's change touched
# (base..red) differs between red and HEAD.
# stdout: {verdict: kept|not_kept, red_sha, head_sha, touched, reasons}.
#   reasons: not_descended, test_changed.
#
# Exit 2: bad input (nothing printed). Exit 3: refused, nothing judged (no
# evidence, record or approved plan, a dirty work tree, a moved base).
# Exit 1: git failure.
# shellcheck disable=SC2153 # TREPO, INIT_* and ARB_* are set by trust.sh
set -eu
die() { echo "repro-check: $*" >&2; exit 2; }
refuse() { echo "repro-check: refusing: $*" >&2; exit 3; }
fail() { echo "repro-check: $*" >&2; exit 1; }
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=/dev/null # trust.sh, a sibling; checked on its own
. "$HERE/trust.sh"

INIT_KEY="" SLICE_KEY="" RED_KEY="" MODE=""
while [ $# -gt 0 ]; do
  case "$1" in
    --init-key) [ $# -ge 2 ] || die "--init-key needs a key"; INIT_KEY="$2"; shift ;;
    --slice-key) [ $# -ge 2 ] || die "--slice-key needs a key"; SLICE_KEY="$2"; shift ;;
    --red-key) [ $# -ge 2 ] || die "--red-key needs a key"; RED_KEY="$2"; shift ;;
    red|kept) [ -z "$MODE" ] || die "one mode only"; MODE="$1" ;;
    *) die "unknown argument: $1" ;;
  esac
  shift
done
[ -n "$MODE" ] || die "mode red or kept required"
[ -n "$INIT_KEY" ] || die "--init-key required"
[ -n "$SLICE_KEY" ] || die "--slice-key required"
[ "$MODE" = red ] || [ -n "$RED_KEY" ] || die "kept needs --red-key"

IN="$(cat)"
printf '%s' "$IN" | jq -e 'type == "object"' >/dev/null 2>&1 || die "stdin is not a JSON object"
arb_trusted_root
arb_load_init "$IN" "$INIT_KEY" || die "$ARB_ERR"

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
arb_load_plan "$(arb_getpath "$IN" "$SLICE_KEY")" "$TMP" || refuse "$ARB_ERR"
arb_sync || refuse "$ARB_ERR"
[ -z "$(arb_dirty)" ] || refuse "the work tree has uncommitted changes"
arb_fetch_target || fail "$ARB_ERR"
arb_check_base "$ARB_HEAD" || refuse "$ARB_ERR"
RDIR="$TR/evidence/$INIT_RUN/repro"

# lines_json <file>: a JSON array of its lines.
lines_json() { jq -Rn '[inputs | select(. != "")]' < "$1"; }

if [ "$MODE" = red ]; then
  SUM="$TR/evidence/$INIT_RUN/$ARB_HEAD/summary.json"
  [ -f "$SUM" ] || refuse "no gate evidence for $ARB_HEAD (run gates.sh with build,go-tests first)"
  jq -e --arg h "$ARB_HEAD" --arg b "$INIT_BASE" --arg r "$INIT_RUN" --arg t "${ARB_TEST_MODE:-}" '
    .head_sha == $h and .base_sha == $b and .run_id == $r and (.runner == "container" or $t == "1")' \
    "$SUM" >/dev/null 2>&1 || refuse "the gate evidence is not for this commit, base, run and the gate container"

  arb_names "$TMP/files" --no-renames "$INIT_BASE" "$ARB_HEAD" || fail "${ARB_ERR:-git diff failed}"
  : > "$TMP/nontest"
  while IFS= read -r p; do
    case "$p" in
      *_test.go|testdata/*|*/testdata/*) ;;
      *) printf '%s\n' "$p" >> "$TMP/nontest" ;;
    esac
  done < "$TMP/files"

  MOD="$(tg show "$ARB_HEAD:go.mod" 2>/dev/null | sed -n 's/^module[[:space:]]\{1,\}\([^[:space:]]*\).*/\1/p' | head -n 1)"
  [ -n "$MOD" ] || refuse "no module path in go.mod at $ARB_HEAD"
  jq -r --arg m "$MOD" '.root_tests // [] | .[] |
      (if .dir == "." or .dir == "" then $m else $m + "/" + (.dir | sub("/+$"; "")) end) + " " + .name' \
    "$TMP/plan.json" > "$TMP/roots"
  [ -s "$TMP/roots" ] || refuse "the approved plan names no root test"

  jq -n --slurpfile s "$SUM" --argjson files "$(lines_json "$TMP/files")" \
     --argjson nontest "$(lines_json "$TMP/nontest")" --argjson roots "$(lines_json "$TMP/roots")" \
     --arg h "$ARB_HEAD" --arg b "$INIT_BASE" '
    $s[0] as $sum
    | ($sum.new_failures // []) as $nf
    | [ (if ($files | length) == 0 then "no_change" else empty end),
        (if ($nontest | length) > 0 then "non_test_change" else empty end),
        (if $sum.gates.build.status != "pass" then "build_not_passing" else empty end),
        (if $sum.gates["go-tests"].status != "fail" then "go_tests_not_failing" else empty end),
        (if ($roots | all(. as $r | $nf | index([$r]))) then empty else "root_test_not_failing" end)
      ] as $reasons
    | {verdict: (if ($reasons | length) == 0 then "red" else "not_red" end),
       red_sha: $h, base_sha: $b, root_tests: $roots, files: $files,
       non_test_files: $nontest, reasons: $reasons}' > "$TMP/out"
  if jq -e '.verdict == "red"' "$TMP/out" >/dev/null; then
    mkdir -p "$RDIR"
    jq --arg r "$INIT_RUN" --arg p "$PLAN_SHA" '. + {run_id: $r, plan_sha256: $p}' "$TMP/out" > "$RDIR/.$ARB_HEAD.tmp"
    mv "$RDIR/.$ARB_HEAD.tmp" "$RDIR/$ARB_HEAD.json"
  fi
  cat "$TMP/out"
  exit 0
fi

# kept
RED="$(arb_getpath "$IN" "$RED_KEY.red_sha" | jq -r '. // "" | tostring')"
printf '%s\n' "$RED" | grep -qE '^[0-9a-f]{40}([0-9a-f]{24})?$' || refuse "the node at '$RED_KEY' names no red_sha"
REC="$RDIR/$RED.json"
[ -f "$REC" ] || refuse "no red record for $RED in this run"
jq -e --arg h "$RED" --arg b "$INIT_BASE" --arg r "$INIT_RUN" --arg p "$PLAN_SHA" '
  .verdict == "red" and .red_sha == $h and .base_sha == $b and .run_id == $r and .plan_sha256 == $p' \
  "$REC" >/dev/null 2>&1 || refuse "the record for $RED is not a red verdict of this run, base and plan"
tg cat-file -e "$RED^{commit}" 2>/dev/null || refuse "the red commit $RED is not in the fetched history"

: > "$TMP/touched"
if tg merge-base --is-ancestor "$RED" "$ARB_HEAD"; then
  DESC=true
  arb_names "$TMP/redfiles" --no-renames "$INIT_BASE" "$RED" || fail "${ARB_ERR:-git diff failed}"
  arb_names "$TMP/since" --no-renames "$RED" "$ARB_HEAD" || fail "${ARB_ERR:-git diff failed}"
  sort -u "$TMP/redfiles" > "$TMP/a"; sort -u "$TMP/since" > "$TMP/b"
  comm -12 "$TMP/a" "$TMP/b" > "$TMP/touched"
else
  DESC=false
fi
jq -n --arg r "$RED" --arg h "$ARB_HEAD" --argjson d "$DESC" --argjson t "$(lines_json "$TMP/touched")" '
  [ (if $d then empty else "not_descended" end), (if ($t | length) > 0 then "test_changed" else empty end) ] as $reasons
  | {verdict: (if ($reasons | length) == 0 then "kept" else "not_kept" end),
     red_sha: $r, head_sha: $h, touched: $t, reasons: $reasons}'
