#!/bin/sh
# epic-dispatch.sh: ARB-epic's dispatcher, the only writer of an epic's
# state.json (docs/designs/2026-12-03-arb-epic.md, "State").
#
#   epic-dispatch.sh --approve --init-key <key> --epic <slug> \
#                    --generation-key <key> --check-key <key> \
#                    --verdict-key <key> --judge-family <f>
#
# --approve (Stage 3): records the critic's approval of a commit the plan
# check passed, as the epic's open plans generation g<n>:
#   1. The commit is pinned in the epic's trusted repo,
#      <trusted root>/epics/<epic>/repo, as refs/arb/plans/g<n>. It is
#      fetched from the run's trusted repo (<trusted root>/repos/<run_id>),
#      where epic-plans.sh's fetch put it; the work tree is never read, so a
#      missing or broken checkout cannot block an approval.
#   2. The approval, plans/g<n>.json: the commit, the run, base, epic branch
#      (init.target), epic scope, final target, the judge's family, and the
#      check record's slices (plan hashes, dependencies, contract flags,
#      statuses, halts).
#   3. state.json is replaced atomically, pointing at that approval. This is
#      the single commit point. Each slice starts pending, halted, blocked or
#      contract (a ready contract slice).
# A pin or approval file that state.json does not point at is an uncommitted
# leftover of a step that stopped part way (a crash, a signal, maintenance);
# a later approval of that generation replaces it (the pin by compare-and-
# swap). Once state.json points at g<n>, its pin and file are never changed:
# approving the same commit again adopts them, after checking the pin still
# holds the commit and the file still names it; any other commit is refused
# (a new approval needs a replan request first).
#
# GENERATION. The open generation is 1 with no state.json, else state.json's
# generation when it has no approval yet (a replan request moved it on). The
# value at --generation-key, the generation this run routed on, must equal it:
# an approval made before a replan never fills the generation the replan
# opened (generation_moved).
#
# REPLAN CARRY-OVER. Consumed request ids are kept. A slice merged under an
# earlier generation keeps its entry when the new plans list it again, and
# moves to `retired` when they do not, so no merge is ever forgotten. The
# attempt high-water mark of every slice id ever seen is kept in `attempts`,
# and a slice's entry starts at that mark, so an attempt slug is never reused.
#
# TRUSTED (trust.sh): the arguments; the init output at --init-key; the
# outputs of script nodes and of judge-verdict.sh at the keys the arguments
# name (node outputs live in the engine's variable store, which no process
# writes); and records under the trusted root. The check output names the
# commit; the approval also needs epic-plans.sh's pass record for it in this
# run, <trusted root>/epics/<epic>/checks/<run_id>/<commit>.json, which is
# copied once and only that copy is validated and used. The verdict must be
# exactly approve. The manifest pairs each check node with the critic that
# read its commit; DR-001's residual (a doer process rewriting the trusted
# root) is bounded by the record copy and the checks above, not closed.
#
# LOCK: flock on <trusted root>/epics/<epic>/state.lock, taken before any
# write, waiting ARB_STATE_LOCK_WAIT seconds (default 30); a lock still held
# is epic_busy (exit 1).
# MAINTENANCE: while ~/.arbitron/maintenance exists nothing is written
# (exit 3, routed to a timer and back). It is checked before the lock, after
# the lock wait, and before each of the three writes.
#
# stdout: {approved: true, adopted, generation, commit, approval}.
# Exit 0 approved; 2 bad input (nothing printed); 3 deferred for
# maintenance; 1 refused or failed (a reason on stderr).
# shellcheck disable=SC2153 # INIT_*, TR and TREPO are set by trust.sh
set -eu

die() { echo "epic-dispatch: $*" >&2; exit 2; }
fail() { echo "epic-dispatch: $*" >&2; exit 1; }

HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=/dev/null # trust.sh, a sibling; checked on its own
. "$HERE/trust.sh"

MODE="" INIT_KEY="" EPIC="" GEN_KEY="" CHECK_KEY="" VERDICT_KEY="" FAMILY=""
HAVE_IK="" HAVE_E="" HAVE_G="" HAVE_C="" HAVE_V="" HAVE_F=""
once() { [ -z "$1" ] || die "$2 given twice"; }
while [ $# -gt 0 ]; do
  case "$1" in
    --approve) once "$MODE" "$1"; MODE=approve ;;
    --init-key) [ $# -ge 2 ] || die "$1 needs a value"; once "$HAVE_IK" "$1"; INIT_KEY="$2"; HAVE_IK=1; shift ;;
    --epic) [ $# -ge 2 ] || die "$1 needs a value"; once "$HAVE_E" "$1"; EPIC="$2"; HAVE_E=1; shift ;;
    --generation-key) [ $# -ge 2 ] || die "$1 needs a value"; once "$HAVE_G" "$1"; GEN_KEY="$2"; HAVE_G=1; shift ;;
    --check-key) [ $# -ge 2 ] || die "$1 needs a value"; once "$HAVE_C" "$1"; CHECK_KEY="$2"; HAVE_C=1; shift ;;
    --verdict-key) [ $# -ge 2 ] || die "$1 needs a value"; once "$HAVE_V" "$1"; VERDICT_KEY="$2"; HAVE_V=1; shift ;;
    --judge-family) [ $# -ge 2 ] || die "$1 needs a value"; once "$HAVE_F" "$1"; FAMILY="$2"; HAVE_F=1; shift ;;
    *) die "unknown argument: $1" ;;
  esac
  shift
done
[ "$MODE" = approve ] || die "a mode is required: --approve"
[ -n "$INIT_KEY" ] || die "--init-key not given"
[ -n "$HAVE_E" ] || die "--epic not given"
[ -n "$GEN_KEY" ] || die "--generation-key not given"
[ -n "$CHECK_KEY" ] || die "--check-key not given"
[ -n "$VERDICT_KEY" ] || die "--verdict-key not given"
[ -n "$HAVE_F" ] || die "--judge-family not given"
case "$EPIC" in ''|*[!a-z0-9-]*) die "--epic must be [a-z0-9-]{1,30}" ;; esac
[ "${#EPIC}" -le 30 ] || die "--epic must be [a-z0-9-]{1,30}"
case "$FAMILY" in ''|*[!a-z0-9-]*) die "--judge-family must be [a-z0-9-]{1,30}" ;; esac
[ "${#FAMILY}" -le 30 ] || die "--judge-family must be [a-z0-9-]{1,30}"
for _k in "$INIT_KEY" "$GEN_KEY" "$CHECK_KEY" "$VERDICT_KEY"; do
  case "$_k" in *[!A-Za-z0-9_.-]*) die "a key must be [A-Za-z0-9_.-]: $_k" ;; esac
done

IN="$(tr '\000' '\001')"
printf '%s' "$IN" | jq -se 'length == 1 and (.[0] | type) == "object"' >/dev/null 2>&1 ||
  die "stdin is not exactly one JSON object"

# The critic's verdict: judge-verdict.sh's output, exactly an approval.
arb_getpath "$IN" "$VERDICT_KEY" | jq -e '.verdict == "approve" and .must_fix == []' >/dev/null 2>&1 ||
  die "the verdict at $VERDICT_KEY is not an approval"

MAINT="${HOME:-}/.arbitron/maintenance"
maint() { [ ! -e "$MAINT" ] || { echo "epic-dispatch: maintenance: deferred" >&2; exit 3; }; }
arb_trusted_root || fail "$ARB_ERR"
maint
arb_load_init "$IN" "$INIT_KEY" || fail "$ARB_ERR"

# The check output's commit, validated as a whole JSON string before it is
# ever used in a path.
COMMIT="$(arb_getpath "$IN" "$CHECK_KEY" |
  jq -r 'if type == "object" and .verdict == "pass" and (.commit | type) == "string"
           and (.commit | test("^[0-9a-f]{40}$")) then .commit else "" end' 2>/dev/null)" || COMMIT=""
[ -n "$COMMIT" ] || fail "the check at $CHECK_KEY did not pass"
EXPECT="$(arb_getpath "$IN" "$GEN_KEY" |
  jq -r 'if type == "number" and . >= 1 and . == floor and . < 1000000 then tostring else "" end' 2>/dev/null)" || EXPECT=""
[ -n "$EXPECT" ] || fail "no generation at $GEN_KEY"

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
trap 'exit 1' HUP INT TERM

ER="$TR/epics/$EPIC"
mkdir -p "$ER" || fail "cannot create $ER"
exec 7>>"$ER/state.lock" || fail "cannot open the state lock"
flock -w "${ARB_STATE_LOCK_WAIT:-30}" 7 || fail "epic_busy: the state lock is held"
maint

# The check record: one private copy, validated and then used.
cp "$ER/checks/$INIT_RUN/$COMMIT.json" "$TMP/rec.json" 2>/dev/null ||
  fail "no plan-check record for $COMMIT in this run"
jq -e --arg e "$EPIC" --arg c "$COMMIT" --arg r "$INIT_RUN" \
  '.verdict == "pass" and .epic == $e and .commit == $c and .run_id == $r and (.slices | type) == "array" and (.slices | length) > 0' \
  "$TMP/rec.json" >/dev/null 2>&1 || fail "the plan-check record for $COMMIT is not a pass of this epic and run"

EREPO="$ER/repo"
er() {
  GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null GIT_TERMINAL_PROMPT=0 GIT_ATTR_NOSYSTEM=1 \
    git -C "$EREPO" -c core.hooksPath=/dev/null -c core.fsmonitor=false "$@"
}

# --- the current state ---------------------------------------------------------
STATE="$ER/state.json"
if [ -e "$STATE" ]; then
  cp "$STATE" "$TMP/old.json" 2>/dev/null || fail "cannot read state.json"
  jq -e '(type == "object") and (.generation | type) == "number" and .generation >= 1 and .generation == (.generation | floor)
         and (.approval == null or .approval == "plans/g\(.generation).json")
         and (.slices | type) == "object" and (.consumed | type) == "array"
         and ((.attempts // {}) | type) == "object" and ((.retired // {}) | type) == "object"' "$TMP/old.json" >/dev/null 2>&1 ||
    fail "state.json is unreadable; it is never replaced blind"
  GEN="$(jq -r .generation "$TMP/old.json")"
  if [ "$(jq -r '.approval // ""' "$TMP/old.json")" != "" ]; then
    _prev="$(jq -r --argjson g "$GEN" 'if .generation == $g and (.commit | type) == "string" then .commit else "" end' \
      "$ER/plans/g$GEN.json" 2>/dev/null)" || _prev=""
    [ -n "$_prev" ] || fail "the committed approval plans/g$GEN.json is missing or unreadable"
    [ "$_prev" = "$COMMIT" ] || fail "generation $GEN is already approved at $_prev; a new approval needs a replan request"
    [ "$GEN" = "$EXPECT" ] || fail "generation_moved: this run routed on generation $EXPECT, the state is at $GEN"
    _pin="$(er rev-parse --verify -q "refs/arb/plans/g$GEN" 2>/dev/null)" || _pin=""
    [ "$_pin" = "$COMMIT" ] || fail "the pin refs/arb/plans/g$GEN does not hold $COMMIT"
    er cat-file -e "$COMMIT^{commit}" 2>/dev/null || fail "the pinned commit $COMMIT is missing from the epic's trusted repo"
    jq -nc --argjson g "$GEN" --arg c "$COMMIT" \
      '{approved: true, adopted: true, generation: $g, commit: $c, approval: "plans/g\($g).json"}'
    exit 0
  fi
else
  printf '{"slices": {}, "consumed": []}' > "$TMP/old.json"
  GEN=1
fi
[ "$GEN" = "$EXPECT" ] || fail "generation_moved: this run routed on generation $EXPECT, the open generation is $GEN"

# --- 1. the pin ------------------------------------------------------------------
TREPO="$TR/repos/$INIT_RUN"
[ -d "$TREPO/.git" ] || fail "the run's trusted repo is missing"
tg cat-file -e "$COMMIT^{commit}" 2>/dev/null || fail "the checked commit $COMMIT is not in the run's trusted repo"
jq --argjson g "$GEN" --arg t "$INIT_TARGET" --arg f "$FAMILY" --arg rec "checks/$INIT_RUN/$COMMIT.json" \
  '{generation: $g, epic, commit, run_id, base_sha, epic_branch: $t, epic_scope, final_target,
    judge_family: $f, check_record: $rec, slices}' "$TMP/rec.json" > "$TMP/g.json" || fail "cannot build the approval"

maint
if [ ! -d "$EREPO" ]; then
  GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null git init -q --bare "$EREPO" >/dev/null 2>&1 ||
    fail "cannot create the epic's trusted repo"
fi
PIN="refs/arb/plans/g$GEN"
_have="$(er rev-parse --verify -q "$PIN" 2>/dev/null)" || _have=""
if [ "$_have" != "$COMMIT" ]; then
  tg update-ref "refs/arb/approve/$COMMIT" "$COMMIT" || fail "cannot stage the commit for the pin"
  er fetch --quiet --no-tags --no-write-fetch-head "file://$TREPO" "refs/arb/approve/$COMMIT:refs/arb/incoming/$COMMIT" \
    >/dev/null 2>&1 || fail "cannot fetch the commit into the epic's trusted repo"
  # Compare-and-swap: create, or replace exactly the leftover seen above.
  er update-ref "$PIN" "$COMMIT" "${_have:-}" || fail "cannot set the pin $PIN"
  er update-ref -d "refs/arb/incoming/$COMMIT" || true
  [ -z "$_have" ] || echo "epic-dispatch: replaced the uncommitted pin $PIN ($_have)" >&2
fi

# --- 2. the approval file (uncommitted until step 3) -----------------------------
maint
mkdir -p "$ER/plans" || fail "cannot create $ER/plans"
GFILE="$ER/plans/g$GEN.json"
if ! jq -e --slurpfile n "$TMP/g.json" '. == $n[0]' "$GFILE" >/dev/null 2>&1; then
  [ ! -e "$GFILE" ] || echo "epic-dispatch: replaced the uncommitted plans/g$GEN.json" >&2
  _gt="$(mktemp "$ER/plans/.g.XXXXXX")" || fail "cannot write the approval"
  cp "$TMP/g.json" "$_gt" && mv -f "$_gt" "$GFILE" || { rm -f "$_gt"; fail "cannot write the approval"; }
fi

# --- 3. state.json, atomically: the commit point --------------------------------
NOW="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
jq --arg e "$EPIC" --argjson g "$GEN" --arg now "$NOW" --slurpfile a "$TMP/g.json" '
  . as $old
  | ($a[0].slices | map(.id)) as $ids
  | (reduce (($old.slices // {}) | to_entries[]) as $x (($old.attempts // {});
       .[$x.key] = ([.[$x.key] // 0, ($x.value.attempt // 0)] | max))) as $hw
  | {epic: $e, generation: $g, approval: "plans/g\($g).json",
     slices: ($a[0].slices | map(. as $s | {key: .id, value:
       (if ($old.slices[$s.id].status // "") == "merged" then $old.slices[$s.id]
        else {status: (if $s.status == "halted" then "halted" elif $s.status == "blocked" then "blocked"
                       elif $s.contract then "contract" else "pending" end),
              attempt: ($hw[$s.id] // 0), child: null, pr: null, head: null, outcome: null, changed_at: $now} end)})
       | from_entries),
     attempts: $hw,
     retired: (($old.retired // {}) + (($old.slices // {})
       | with_entries(select(.value.status == "merged" and (.key as $k | $ids | index($k) | not))))),
     consumed: $old.consumed}' "$TMP/old.json" > "$TMP/state.json" || fail "cannot build state.json"
maint
_st="$(mktemp "$ER/.state.XXXXXX")" || fail "cannot write state.json"
cp "$TMP/state.json" "$_st" && mv -f "$_st" "$STATE" || { rm -f "$_st"; fail "cannot write state.json"; }

jq -nc --argjson g "$GEN" --arg c "$COMMIT" \
  '{approved: true, adopted: false, generation: $g, commit: $c, approval: "plans/g\($g).json"}'
