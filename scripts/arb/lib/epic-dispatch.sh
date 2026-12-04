#!/bin/sh
# epic-dispatch.sh: ARB-epic's dispatcher, the only writer of an epic's
# state.json (docs/designs/2026-12-03-arb-epic.md, "State").
#
#   epic-dispatch.sh --approve --init-key <key> --epic <slug> \
#                    --check-key <key> --verdict-key <key> --judge-family <f>
#
# --approve (Stage 3): records the critic's approval of a commit the plan
# check passed, as the epic's next plans generation:
#   1. The commit is pinned in the epic's trusted repo,
#      <trusted root>/epics/<epic>/repo, as refs/arb/plans/g<n>. It comes
#      from the run's trusted repo, where epic-plans.sh's fetch already put
#      it, never from the work tree. A pin is created once and never moved.
#   2. The approval, plans/g<n>.json, is written once (create-only): the
#      commit, the run, base, epic branch (init.target), epic scope, final
#      target, the judge's family, and the check record's slices (plan
#      hashes, dependencies, contract flags, statuses, halts).
#   3. state.json is replaced atomically, pointing at that approval. Each
#      slice starts pending, halted, blocked or contract (a ready contract
#      slice); after a replan a slice already merged keeps its entry, and
#      consumed request ids are kept.
# n is 1 with no state.json, else state.json's generation when it has no
# approval yet (a replan request moved it on). Approving the commit already
# approved for the generation adopts that record and changes nothing; any
# other commit is refused (a new approval needs a replan request first).
#
# TRUSTED (trust.sh): the arguments, the init output at --init-key, and
# records under the trusted root. The check output at --check-key only NAMES
# a commit: the approval needs epic-plans.sh's pass record for that commit in
# this run, <trusted root>/epics/<epic>/checks/<run_id>/<commit>.json. The
# verdict at --verdict-key is judge-verdict.sh's output (a node output in the
# engine's variable store) and must be exactly approve.
#
# LOCK: flock on <trusted root>/epics/<epic>/state.lock for the whole step,
# waiting ARB_STATE_LOCK_WAIT seconds (default 30); a lock still held is
# epic_busy (exit 1).
# MAINTENANCE: while ~/.arbitron/maintenance exists nothing is written
# (exit 3, routed to a timer and back); it is checked again just before
# state.json is replaced.
#
# stdout: {approved: true, adopted, generation, commit, approval}.
# Exit 0 approved; 2 bad input (nothing printed); 3 deferred for
# maintenance; 1 refused or failed (a reason on stderr).
# shellcheck disable=SC2153 # INIT_*, TR, TREPO and ARB_HEAD are set by trust.sh
set -eu

die() { echo "epic-dispatch: $*" >&2; exit 2; }
fail() { echo "epic-dispatch: $*" >&2; exit 1; }

HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=/dev/null # trust.sh, a sibling; checked on its own
. "$HERE/trust.sh"

MODE="" INIT_KEY="" EPIC="" CHECK_KEY="" VERDICT_KEY="" FAMILY=""
HAVE_IK="" HAVE_E="" HAVE_C="" HAVE_V="" HAVE_F=""
once() { [ -z "$1" ] || die "$2 given twice"; }
while [ $# -gt 0 ]; do
  case "$1" in
    --approve) once "$MODE" "$1"; MODE=approve ;;
    --init-key) [ $# -ge 2 ] || die "$1 needs a value"; once "$HAVE_IK" "$1"; INIT_KEY="$2"; HAVE_IK=1; shift ;;
    --epic) [ $# -ge 2 ] || die "$1 needs a value"; once "$HAVE_E" "$1"; EPIC="$2"; HAVE_E=1; shift ;;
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
[ -n "$CHECK_KEY" ] || die "--check-key not given"
[ -n "$VERDICT_KEY" ] || die "--verdict-key not given"
[ -n "$HAVE_F" ] || die "--judge-family not given"
case "$EPIC" in ''|*[!a-z0-9-]*) die "--epic must be [a-z0-9-]{1,30}" ;; esac
[ "${#EPIC}" -le 30 ] || die "--epic must be [a-z0-9-]{1,30}"
case "$FAMILY" in ''|*[!a-z0-9-]*) die "--judge-family must be [a-z0-9-]{1,30}" ;; esac
[ "${#FAMILY}" -le 30 ] || die "--judge-family must be [a-z0-9-]{1,30}"
for _k in "$INIT_KEY" "$CHECK_KEY" "$VERDICT_KEY"; do
  case "$_k" in *[!A-Za-z0-9_.-]*) die "a key must be [A-Za-z0-9_.-]: $_k" ;; esac
done

IN="$(tr '\000' '\001')"
printf '%s' "$IN" | jq -se 'length == 1 and (.[0] | type) == "object"' >/dev/null 2>&1 ||
  die "stdin is not exactly one JSON object"

# The critic's verdict: judge-verdict.sh's output, exactly an approval.
arb_getpath "$IN" "$VERDICT_KEY" | jq -e '.verdict == "approve" and .must_fix == []' >/dev/null 2>&1 ||
  die "the verdict at $VERDICT_KEY is not an approval"

arb_trusted_root || fail "$ARB_ERR"
MAINT="${HOME:-}/.arbitron/maintenance"
[ ! -e "$MAINT" ] || { echo "epic-dispatch: maintenance: deferred" >&2; exit 3; }
arb_load_init "$IN" "$INIT_KEY" || fail "$ARB_ERR"

# The check output names a commit; only the trusted record vouches for it.
COMMIT="$(arb_getpath "$IN" "$CHECK_KEY" | jq -r 'if type == "object" and .verdict == "pass" then .commit else "" end | tostring')" ||
  fail "cannot read the check output at $CHECK_KEY"
printf '%s\n' "$COMMIT" | grep -qE '^[0-9a-f]{40}$' || fail "the check at $CHECK_KEY did not pass"
ER="$TR/epics/$EPIC"
REC="$ER/checks/$INIT_RUN/$COMMIT.json"
[ -f "$REC" ] || fail "no plan-check record for $COMMIT in this run"
jq -e --arg e "$EPIC" --arg c "$COMMIT" --arg r "$INIT_RUN" \
  '.verdict == "pass" and .epic == $e and .commit == $c and .run_id == $r and (.slices | type) == "array" and (.slices | length) > 0' \
  "$REC" >/dev/null 2>&1 || fail "the plan-check record for $COMMIT is not a pass of this epic and run"

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT HUP INT TERM

mkdir -p "$ER/plans" || fail "cannot create $ER"
exec 7>>"$ER/state.lock" || fail "cannot open the state lock"
flock -w "${ARB_STATE_LOCK_WAIT:-30}" 7 || fail "epic_busy: the state lock is held"

# --- the current state ---------------------------------------------------------
STATE="$ER/state.json"
if [ -e "$STATE" ]; then
  jq -e '(type == "object") and (.generation | type) == "number" and .generation >= 1 and .generation == (.generation | floor)
         and (.approval == null or .approval == "plans/g\(.generation).json")
         and (.slices | type) == "object" and (.consumed | type) == "array"' "$STATE" >/dev/null 2>&1 ||
    fail "state.json is unreadable; it is never replaced blind"
  cp "$STATE" "$TMP/old.json" || fail "cannot read state.json"
  GEN="$(jq -r .generation "$TMP/old.json")"
  if [ "$(jq -r '.approval // ""' "$TMP/old.json")" != "" ]; then
    _prev="$(jq -r .commit "$ER/plans/g$GEN.json" 2>/dev/null)" || fail "cannot read the approval of generation $GEN"
    if [ "$_prev" = "$COMMIT" ]; then
      jq -nc --argjson g "$GEN" --arg c "$COMMIT" \
        '{approved: true, adopted: true, generation: $g, commit: $c, approval: "plans/g\($g).json"}'
      exit 0
    fi
    fail "generation $GEN is already approved at $_prev; a new approval needs a replan request"
  fi
else
  printf '{"slices": {}, "consumed": []}' > "$TMP/old.json"
  GEN=1
fi

# --- 1. the pin ------------------------------------------------------------------
arb_sync || fail "$ARB_ERR"
tg cat-file -e "$COMMIT^{commit}" 2>/dev/null || fail "the checked commit $COMMIT is not in the run's trusted repo"
EREPO="$ER/repo"
er() {
  GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null GIT_TERMINAL_PROMPT=0 GIT_ATTR_NOSYSTEM=1 \
    git -C "$EREPO" -c core.hooksPath=/dev/null -c core.fsmonitor=false "$@"
}
if [ ! -d "$EREPO" ]; then
  GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null git init -q --bare "$EREPO" >/dev/null 2>&1 ||
    fail "cannot create the epic's trusted repo"
fi
PIN="refs/arb/plans/g$GEN"
_have="$(er rev-parse --verify -q "$PIN" 2>/dev/null || true)"
if [ -z "$_have" ]; then
  tg update-ref "refs/arb/approve/$COMMIT" "$COMMIT" || fail "cannot stage the commit for the pin"
  er fetch --quiet --no-tags --no-write-fetch-head "file://$TREPO" "refs/arb/approve/$COMMIT:refs/arb/incoming/$COMMIT" \
    >/dev/null 2>&1 || fail "cannot fetch the commit into the epic's trusted repo"
  er update-ref "$PIN" "$COMMIT" "" || fail "cannot create the pin $PIN"
  er update-ref -d "refs/arb/incoming/$COMMIT" || true
elif [ "$_have" != "$COMMIT" ]; then
  fail "the pin $PIN already holds $_have; it is never moved"
fi

# --- 2. the approval, create-only ------------------------------------------------
jq --argjson g "$GEN" --arg t "$INIT_TARGET" --arg f "$FAMILY" --arg rec "checks/$INIT_RUN/$COMMIT.json" \
  '{generation: $g, epic, commit, run_id, base_sha, epic_branch: $t, epic_scope, final_target,
    judge_family: $f, check_record: $rec, slices}' "$REC" > "$TMP/g.json" || fail "cannot build the approval"
GFILE="$ER/plans/g$GEN.json"
if [ -e "$GFILE" ]; then
  jq -e --slurpfile n "$TMP/g.json" '. == $n[0]' "$GFILE" >/dev/null 2>&1 ||
    fail "plans/g$GEN.json already exists with other content; it is never overwritten"
else
  _gt="$(mktemp "$ER/plans/.g.XXXXXX")" || fail "cannot write the approval"
  cp "$TMP/g.json" "$_gt" || { rm -f "$_gt"; fail "cannot write the approval"; }
  # ln: create-only, atomic; a concurrent writer's file is never replaced.
  ln "$_gt" "$GFILE" 2>/dev/null || { rm -f "$_gt"; fail "plans/g$GEN.json appeared meanwhile; it is never overwritten"; }
  rm -f "$_gt"
fi

# --- 3. state.json, atomically --------------------------------------------------
NOW="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
jq --arg e "$EPIC" --argjson g "$GEN" --arg now "$NOW" --slurpfile a "$TMP/g.json" '
  . as $old
  | {epic: $e, generation: $g, approval: "plans/g\($g).json",
     slices: ($a[0].slices | map(. as $s | {key: .id, value:
       (if ($old.slices[$s.id].status // "") == "merged" then $old.slices[$s.id]
        else {status: (if $s.status == "halted" then "halted" elif $s.status == "blocked" then "blocked"
                       elif $s.contract then "contract" else "pending" end),
              attempt: 0, child: null, pr: null, head: null, outcome: null, changed_at: $now} end)})
       | from_entries),
     consumed: $old.consumed}' "$TMP/old.json" > "$TMP/state.json" || fail "cannot build state.json"
[ ! -e "$MAINT" ] || { echo "epic-dispatch: maintenance: deferred" >&2; exit 3; }
_st="$(mktemp "$ER/.state.XXXXXX")" || fail "cannot write state.json"
cp "$TMP/state.json" "$_st" && mv -f "$_st" "$STATE" || { rm -f "$_st"; fail "cannot write state.json"; }

jq -nc --argjson g "$GEN" --arg c "$COMMIT" \
  '{approved: true, adopted: false, generation: $g, commit: $c, approval: "plans/g\($g).json"}'
