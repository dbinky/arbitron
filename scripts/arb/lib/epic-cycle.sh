# shellcheck shell=sh
# shellcheck disable=SC2153,SC2016 # INIT_*, TR, EPIC, MAXF, HERE come from epic-dispatch.sh; jq programs are single-quoted
# epic-cycle.sh: ONE dispatcher cycle, sourced by epic-dispatch.sh --cycle
# (never run on its own). docs/designs/2026-12-03-arb-epic.md, "Dispatcher"
# and "Merge rule".
#
#   epic-dispatch.sh --cycle --init-key <key> --epic <slug> --max-in-flight <3-6>
#                    --merges <owner|auto>
#
# stdout, one JSON object:
#   {action: start | wait | done | stuck, reason, slices: {<id>: {status,
#    attempt, blocker}}, start: {slice, inputs} (only with start)}
# start.inputs are the ARB-slice inputs only the dispatcher knows (slug,
# plan_path, plans_dir_path, pr_title, pr_body, arb_launch, expect_*: the
# plan hash and its path, ancestors, fresh); the
# spawn node maps repo_url, target, gomodcache and npmcache from the epic's
# own inputs. Exit 0 with any action; 2 bad input; 1 a local failure (a
# reason on stderr; the state is unchanged or committed, never half written).
#
# ONE CYCLE, in order (the design's numbering):
# 1. While ~/.arbitron/maintenance exists, nothing is written: wait.
# 2. The state lock; held elsewhere: stuck epic_busy. state.json and its
#    approval must exist and agree (no approval: stuck no_approval).
#    Orchestrator requests (requests/<id>.json, trusted) are applied, each
#    with its id in `consumed` in the same replacement as its transition.
#    Reconcile, from authoritative sources only:
#      - the plans PR (head branch arb/<epic>-plans-g<gen>, found on GitHub);
#      - launching slices, from the engine's children of the recorded
#        spawning instance, by their exact `slug` input;
#      - running slices, from their child's own row and variables;
#      - approved slices and the plans PR, when GitHub shows them merged.
#    A read error from GitHub or the engine ends the cycle having changed
#    nothing but the error count (the design): nothing this cycle learned is
#    committed before its result, except the intent that precedes an
#    external action. The result is wait, and after 6 such cycles in a row
#    stuck unreachable; any other result resets the count.
# 3. At most one mutation: closing one superseded plans PR, else the plans
#    PR's merge, else one eligible approved slice's merge, else one start.
#    Each external action is preceded by a committed intent (merging,
#    launching) and a maintenance check.
# 4. The result: done (every slice merged), start, wait, or stuck. A replan
#    pending for this generation (trust.sh arb_replan_pending) is stuck
#    replan_pending after reconciliation, before any mutation.
#
# LAUNCHES (the design's state model, DR-007). A start is recorded as
# `launching` (launch: slug, arb:<uuid> token, spawner, reserved false, at)
# BEFORE its admission reservation, and launch.reserved turns true, durably,
# before `start` is returned. reserved=false proves no start was returned:
# the same spawner, with no replan pending, resumes it (admission's
# `already` then means its own reservation of that unique token). Every
# other way out of launching without a known child opens a fence
# (state.fences): another spawner or a pending replan (reservation_orphaned),
# a reserved launch with no child after 30 minutes or once its spawner has
# ended (launch_stalled, and the run stops stuck), an ambiguous child, a
# reservation conflict, a failed recheck. A fenced launch is never resumed
# or adopted; each cycle looks for its late child, which attaches only in
# the fence's own generation (later ones record it in leftovers), and the
# orchestrator closes it (close_fence) before the slice is retried. An
# instance with 400 children starts nothing (decision 0011): stuck
# spawner_full; its successor fences what it left launching.
#
# OWNER MERGES (--merges owner, decision 0009). The owner_merge blocker is a hint,
# re-derived each cycle: a read error drops it (unreachable). Until doers cannot edit pull
# requests, the dispatcher sends no merge. A plans PR that would be merged is
# reported (wait plans_owner_merge); a slice that would be merged stays
# approved with blocker owner_merge and does not hold up other slices. No
# intent is recorded. The owner's merge is adopted by reconciliation, as any
# merge by hand: owner_merge true, the head and branch checked.
#
# MERGES. A merge is sent once: its intent (head, PR, the one redaction-bound
# text) is committed with sent false, then sent true, then the PUT goes. A
# sent intent is never sent again. GitHub's record resolves it: merged (the
# confirmed SHA, when the answer came, must match; owner_merge false when the
# answer came, null when it was lost, true with no sent intent), or a definite
# (4xx) refusal (the intent goes). Any other outcome keeps the sent intent,
# whatever the PR then shows. GitHub's confirmed answer is recorded even under
# maintenance (a record, not an action). Sent intents are settled first,
# through the PR's recorded number (plans: before the superseded sweep). An
# unanswered send whose PR is seen explicitly open and unmerged for six
# consecutive cycles (a read error, a closed PR or a 404 breaks the streak) is
# settled as not merged (GitHub merges synchronously) and a fresh send may
# follow; six consecutive closed or missing reads leave it unresolved, and an
# answered one GitHub never shows unconfirmed: stuck (plans) or blocked
# merge_unresolved / merge_unconfirmed (a slice), for the owner, the intent
# kept. A refusal clears the intent only when the PR is then shown open. Requests for a slice wait while its sent merge is unresolved. A
# slice waiting on its merge does not hold up others. (DR-004 Q4.)
#
# TRUSTED: the arguments, the init output (repo_url, epic branch = target,
# run_id, workspace), records under the trusted root (state, approvals,
# requests, gate evidence, the admission record), the engine's own rows and
# variables (read through the trusted loopback API; script-node outputs and
# inputs, never model text), and GitHub's API. The spawning instance is this
# instance's own id: the last element of init.workspace, under
# workspaces/instances/, a UUID.
#
# RESIDUAL: GitHub's merge endpoint pins the head, not the base, nor the PR
# text the redaction check judged. The read just before the merge checks the
# base and that text (by hash, against the bound redaction notice); a
# retarget or edit after that read is not prevented, and a merge GitHub then
# shows on another base is recorded foreign_merge, never merged.

# --- output and failure helpers -----------------------------------------------------
# out <action> <reason>: prints the result from the working state and exits 0.
# Every result but unreachable (and the no-write maintenance and busy ones)
# resets the read-error count first.
out() {
  # The exits that commit nothing are waits and stops by reason; a start's
  # reason is a slice id, which may be spelled like one of them.
  _bare=""; case "$1:$2" in wait:unreachable|wait:maintenance|stuck:unreachable|stuck:epic_busy) _bare=1 ;; esac
  if [ -z "${_OUTING:-}" ] && [ -f "$TMP/st0.json" ]; then
    case "$_bare" in
      1) ;;
      *) _OUTING=1; st '.unreachable = 0'
         # A cycle that ends before 2d never observed the sent slice merges:
         # their streaks restart (decision 0012 counts consecutive cycles).
         [ -n "${OBSERVED_2D:-}" ] ||
           st '.slices |= map_values(if (.merging.sent // false) == true then .merging.waits = 0 | .merging.nonopen = 0 else . end)'
         save ;;
    esac
  fi
  # While a replan waits for the generation to drain, a wait says so; the
  # drain is read again from the working state at every such exit, so a
  # slice settled after the first check (the cycle's own merge, say) stops
  # the cycle replan_pending at once.
  if [ "$1" = wait ] && [ -n "${REPLAN_DRAIN:-}" ] && [ -z "$_bare" ]; then
    _drc=0; arb_epic_draining "$TMP/st.json" || _drc=$?
    case "$_drc" in
      0) set -- wait replan_draining ;;
      1) set -- stuck replan_pending ;;
      *) fail "state.json has a malformed merge intent" ;;
    esac
  fi
  _mx=""; [ "$1:$2" != wait:maintenance ] || _mx=1
  # The whole result is built first; the flag is checked last, with nothing
  # read after it (S2). Nothing is started, and no one is told to merge,
  # while the flag is set, whatever was saved first (a save with no change
  # never checks it); a maintenance result shows only what is committed, with
  # no owner_merge hint.
  [ -n "$_mx" ] || out_build "$1" "$2" > "$TMP/res.json" || fail "cannot print the result"
  if [ -n "$_mx" ] || { [ -e "$MAINT" ] && { [ "$1" = start ] || [ "$2" = plans_owner_merge ] ||
       jq -e 'any(.slices[]; .blocker == "owner_merge")' "$TMP/res.json" >/dev/null 2>&1; }; }; then
    [ ! -f "$TMP/st0.json" ] || cp "$TMP/st0.json" "$TMP/st.json" || fail "cannot print the result"
    out_build wait maintenance > "$TMP/res.json" || fail "cannot print the result"
  fi
  cat "$TMP/res.json" || fail "cannot print the result"
  exit 0
}
# out_build <action> <reason>: the result from the working state.
out_build() {
  jq -c --arg a "$1" --arg r "$2" --slurpfile st "$TMP/st.json" --slurpfile s "$TMP/start.json" --slurpfile ask "$TMP/ask.json" '
    {action: $a, reason: $r,
     slices: ($st[0].slices | with_entries(.value |= {status, attempt, blocker: (.blocker // null)})
              # A maintenance result shows only what is committed, never an
              # owner_merge hint this cycle could not re-derive.
              | if $a == "wait" and $r == "maintenance" then map_values(if .blocker == "owner_merge" then .blocker = null else . end) else . end)}
    + (if $a == "start" then {start: $s[0]} else {} end)
    + (if ($ask[0] | length) > 0 and ($a != "wait" or $r != "maintenance") then {ask: $ask[0]} else {} end)' -n
}
# out_bare <action> <reason>: a result with no state read (maintenance, busy).
out_bare() { jq -nc --arg a "$1" --arg r "$2" '{action: $a, reason: $r, slices: {}}' || fail "cannot print the result"; exit 0; }

# --- the cycle -------------------------------------------------------------------
case "$INIT_WS" in */workspaces/instances/?*) ;; *) fail "init workspace is not under workspaces/instances/" ;; esac
SELF="${INIT_WS##*/}"
printf '%s' "$SELF" | grep -qxE '[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}' ||
  fail "this instance's id (the workspace's last element) is not a UUID"
EBR="$INIT_TARGET"
REPO="$(arb_gh_repo "$INIT_REPO")"
case "$REPO" in github.com/*/*) REPO="${REPO#github.com/}" ;; *) fail "repo_url is not a github.com repository" ;; esac
printf '%s' "$REPO" | grep -qxE '[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+' || fail "repo_url is not owner/name"
command -v gh >/dev/null 2>&1 || fail "gh not found"
arb_api_url || fail "$ARB_ERR"
ER="$TR/epics/$EPIC"
MAINT="${HOME:-}/.arbitron/maintenance"
[ ! -e "$MAINT" ] || out_bare wait maintenance

TMP="$(mktemp -d)" || fail "cannot create a temporary directory"
STAGE=""
trap 'trap "" HUP INT TERM; rm -rf "$TMP"; [ -z "$STAGE" ] || rm -f "$STAGE"' EXIT
trap 'exit 1' HUP INT TERM
echo '{}' > "$TMP/start.json"
# ASK: what the owner or orchestrator must act on, printed with any result.
echo '[]' > "$TMP/ask.json"
ask_add() { jq -c --argjson a "$1" '. + [$a]' "$TMP/ask.json" > "$TMP/ask.n" && mv "$TMP/ask.n" "$TMP/ask.json" || fail "cannot record an ask"; }

[ -d "$ER" ] && [ ! -L "$ER" ] || { printf '{"slices":{}}' > "$TMP/st.json"; out stuck no_approval; }
command exec 7>>"$ER/state.lock" || fail "cannot open the state lock"
flock -w "${ARB_STATE_LOCK_WAIT:-30}" 7 || out_bare stuck epic_busy
[ ! -e "$MAINT" ] || out_bare wait maintenance

# --- state -------------------------------------------------------------------------
STATE="$ER/state.json"
[ -f "$STATE" ] && [ ! -L "$STATE" ] || { printf '{"slices":{}}' > "$TMP/st.json"; out stuck no_approval; }
cp "$STATE" "$TMP/st.json" || fail "cannot read state.json"
arb_strict_json "$TMP/st.json" || fail "state.json is malformed; it is never replaced blind"
# S9: the one validator, on load (and in save, before every replacement).
arb_epic_state_ok "$TMP/st.json" || fail "$ARB_ERR; it is never replaced blind"
jq -e '(type == "object") and (.generation | type) == "number" and (.approval | type) == "string"
       and .approval == "plans/g\(.generation).json" and (.slices | type) == "object"
       and (.consumed | type) == "array" and ((.unreachable // 0) | type) == "number"' "$TMP/st.json" >/dev/null 2>&1 ||
  { jq -e '.approval == null' "$TMP/st.json" >/dev/null 2>&1 && out stuck no_approval; fail "state.json is malformed; it is never replaced blind"; }
GEN="$(jq -r .generation "$TMP/st.json")"
# The committed source is checked as route checks it (S9), before the copy:
# a link (to a valid approval or not) is refused, never followed.
[ -d "$ER/plans" ] && [ ! -L "$ER/plans" ] && [ -f "$ER/plans/g$GEN.json" ] && [ ! -L "$ER/plans/g$GEN.json" ] ||
  fail "the approval plans/g$GEN.json is missing or not a regular file"
cp "$ER/plans/g$GEN.json" "$TMP/g.json" 2>/dev/null || fail "the approval plans/g$GEN.json is missing"
# S9: the same approval check as route and publication.
arb_epic_approval_ok "$TMP/g.json" "$GEN" "$EPIC" "$INIT_REPO" "$EBR" || fail "the approval plans/g$GEN.json: $ARB_ERR"
# S9: the same committed-state check as route and publication.
arb_epic_committed_ok "$TMP/st.json" "$TMP/g.json" "$INIT_REPO" "$EBR" || fail "$ARB_ERR"
PCOMMIT="$(jq -r .commit "$TMP/g.json")"
cp "$TMP/st.json" "$TMP/st0.json"

# THE REQUEST BATCH (S8, decision 0024): the requests directory is read once,
# here, after the state and under the lock. Each regular <id>.json not yet in
# consumed is copied into $TMP/batch/requests; a file unreadable now, or one
# written later, belongs to the next invocation. Nothing below reads the
# directory again.
mkdir -p "$TMP/batch/requests" || fail "cannot hold the request batch"
if [ -d "$ER/requests" ] && [ ! -L "$ER/requests" ]; then
  for _f in "$ER/requests"/*.json; do
    [ -f "$_f" ] && [ ! -L "$_f" ] || continue
    _id="${_f##*/}"; _id="${_id%.json}"
    arb_isx "$_id" '[a-z0-9][a-z0-9-]{0,63}' || continue
    jq -e --arg i "$_id" 'any(.consumed[]; (if type == "object" then .id else . end) == $i)' "$TMP/st.json" >/dev/null && continue
    # One read, the canonical text every check below uses (trust.sh
    # arb_req_print, as route and publication read requests). A request that
    # is not one (malformed, or a number that is not an integer literal) is
    # held as {} and consumed invalid.
    # A read that fails (arb_req_print exit 2) leaves the id unconsumed for
    # the next cycle; only bytes read and found to be no request are {}.
    _rq=0; arb_req_print "$_f" > "$TMP/batch/requests/$_id.json" || _rq=$?
    case "$_rq" in
      0) ;;
      1) printf '{}' > "$TMP/batch/requests/$_id.json" || fail "cannot hold the request batch" ;;
      *) rm -f "$TMP/batch/requests/$_id.json"; echo "epic-dispatch: request $_id unreadable; read next time" >&2 ;;
    esac
  done
fi
# A replan for this generation in the batch (S7): nothing new starts (no
# launch, no resumed launch, no close of an older plans PR); reconciliation
# and the merges of approved slices go on.
REPLAN=""; if arb_replan_pending "$TMP/batch" "$GEN" "$TMP/st.json"; then REPLAN=1; fi

# st <jq args...>: one change to the working state.
st() { jq "$@" "$TMP/st.json" > "$TMP/st.new" && mv "$TMP/st.new" "$TMP/st.json" || fail "cannot update the state"; }
NOW="$(date -u +%Y-%m-%dT%H:%M:%SZ)" && printf '%s' "$NOW" | grep -qxE '[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z' ||
  fail "cannot read the clock"
NOWS="$(date -u +%s)" || fail "cannot read the clock"

# save: replaces state.json atomically and durably with the working state
# (a no-op when unchanged), after a maintenance check.
# save [record]: with `record`, the save records the answer to an action
# already taken (GitHub's confirmed merge) and goes ahead under maintenance:
# the flag stops actions, not the record of one that already happened.
save() {
  cmp -s "$TMP/st.json" "$TMP/st0.json" && return 0
  _rec="${1:-}"
  arb_epic_state_ok "$TMP/st.json" || fail "the cycle would write an invalid state ($ARB_ERR); nothing replaced"
  [ -n "$_rec" ] || [ ! -e "$MAINT" ] || out wait maintenance
  STAGE="$(mktemp "$ER/.state.XXXXXX")" || fail "cannot write state.json"
  cp "$TMP/st.json" "$STAGE" && sync "$STAGE" || fail "cannot write state.json durably"
  # The flag may have appeared while the stage was written: nothing replaced.
  if [ -z "$_rec" ] && [ -e "$MAINT" ]; then rm -f "$STAGE"; STAGE=""; out wait maintenance; fi
  mv -f "$STAGE" "$STATE" || fail "cannot write state.json"
  STAGE=""
  sync "$ER" || fail "state.json was replaced but is not known durable"
  cp "$TMP/st.json" "$TMP/st0.new" && mv -f "$TMP/st0.new" "$TMP/st0.json" || fail "cannot keep the committed state"
}

# commit_settled <slice id | plans>: a landing GitHub's record settled
# (merged, or foreign) is committed on its own at once, as exactly its own
# transition: the committed state with that record taken from the working
# state, the fences of that slice (by token: a late child the landing
# depends on closes its fence in the same write), and only the merge_history
# entries for that target that the committed state lacks. A later read error
# in the same cycle rolls back everything else, never a verified landing; a
# request resolving another target stays tentative with its intent. Like
# `save record`, it records what already happened, so it goes ahead under
# maintenance.
commit_settled() {
  jq --arg s "$1" --slurpfile w "$TMP/st.json" '
    $w[0] as $w
    | (if $s == "plans" then .plans = $w.plans else .slices[$s] = $w.slices[$s] end)
    | ((.merge_history // []) as $c
       | [($w.merge_history // [])[] | select(.target == $s) | . as $e | select(($c | index([$e])) == null)] as $new
       | if ($new | length) > 0 then .merge_history = $c + $new else . end)
    | if $s == "plans" or (($w.fences // []) | any(.slice == $s) | not) then .
      else (.fences // []) as $cf
        | .fences = ([$cf[] | . as $f | ([($w.fences // [])[] | select(.slice == $s and .token == $f.token)] | first) // $f]
                     + [($w.fences // [])[] | select(.slice == $s) | . as $f | select($cf | any(.token == $f.token) | not)])
      end' "$TMP/st0.json" > "$TMP/st.c" || fail "cannot build the settlement"
  cmp -s "$TMP/st.c" "$TMP/st0.json" && return 0
  arb_epic_state_ok "$TMP/st.c" || fail "the cycle would write an invalid state ($ARB_ERR); nothing replaced"
  STAGE="$(mktemp "$ER/.state.XXXXXX")" || fail "cannot write state.json"
  cp "$TMP/st.c" "$STAGE" && sync "$STAGE" || fail "cannot write state.json durably"
  mv -f "$STAGE" "$STATE" || fail "cannot write state.json"
  STAGE=""
  sync "$ER" || fail "state.json was replaced but is not known durable"
  mv -f "$TMP/st.c" "$TMP/st0.json" || fail "cannot keep the committed state"
}

# unreachable <what>: a transient read error. What this cycle has not
# committed is dropped; the count rises.
unreachable() {
  echo "epic-dispatch: read error: $1" >&2
  # Checked: this may run where errexit is suppressed (inside an if).
  { cp "$TMP/st0.json" "$TMP/st.rb" && mv -f "$TMP/st.rb" "$TMP/st.json"; } || fail "cannot restore the committed state"
  # The one exception to "nothing but the count": owner_merge is a hint
  # re-derived by every cycle whose reads succeed, so a cycle that could not
  # finish them never leaves the owner told to merge (--merges owner).
  # Saturated at the stuck threshold: always a count every entry point accepts.
  st '.unreachable = ([(.unreachable // 0) + 1, 6] | min) | .slices |= map_values(if .blocker == "owner_merge" then .blocker = null else . end)'
  save
  [ "$(jq -r .unreachable "$TMP/st.json")" -lt 6 ] || out stuck unreachable
  out wait unreachable
}

# --- reads ---------------------------------------------------------------------------
# eng <path> <out>: an engine read; 0 ok, 4 not found, else unreachable.
# (Every status is captured with `|| _rc=$?`: the caller runs under set -e.)
eng() { _rc=0; arb_api_get "$1" "$2" || _rc=$?; [ "$_rc" -eq 0 ] || [ "$_rc" -eq 4 ] || unreachable "engine $1"; return "$_rc"; }
# stranded_ask <slice> <run> <row json>: with a replan pending, a run the
# engine shows running is a candidate for the owner's exit (L1: its terminal
# write failed, say, and no walker drives it). Candidates are collected, with
# their row's updatedAt, while the rows are read; strand_report then reads
# the walker report once, after every row. updatedAt has whole-second
# precision, so only a row last written in a second before this cycle's
# clock (NOWS, read before any row) is a candidate: any write after the row
# read (a pause, then a resume with a new walker) then carries a later
# second, and the reread sees it. A row written in the cycle's own second
# waits for a later cycle.
: > "$TMP/strand"
stranded_ask() {
  [ -n "$REPLAN" ] || return 0
  _su="$(jq -r --argjson n "$NOWS" '.updatedAt | if type == "string" and test("\\A[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z\\z")
          and ((try fromdateiso8601 catch $n) < $n) then . else "" end' "$3" 2>/dev/null)" || _su=""
  [ -n "$_su" ] || return 0
  printf '%s %s %s\n' "$1" "$2" "$_su" >> "$TMP/strand" || fail "cannot hold the stranded candidates"
}
# strand_report: one GET /system/hold, taken after the candidates' rows were
# read, so a run that started meanwhile is listed. A candidate goes in ask
# only when that report is well formed, the query answers, cleanly, that it
# is not listed, and its row read again after the report is still running
# and unchanged (the same updatedAt): the absence and the running state then
# belong to one interval, not to a run that moved to its review wait, or
# back, in between. No report, a malformed one, a failed query or a failed
# reread adds nothing (it proves nothing, and is no read error).
strand_report() {
  [ -n "$REPLAN" ] && [ -s "$TMP/strand" ] || return 0
  arb_api_get /system/hold "$TMP/hold.json" 2>/dev/null || return 0
  jq -e '(.walkers | type) == "array" and all(.walkers[]; (.instance_id | type) == "string")' "$TMP/hold.json" >/dev/null 2>&1 || return 0
  while read -r _ss _sr _su; do
    _wr=0; jq -e --arg r "$_sr" 'any(.walkers[]; .instance_id == $r)' "$TMP/hold.json" >/dev/null 2>&1 || _wr=$?
    [ "$_wr" -eq 1 ] || continue
    arb_api_get "/instances/$_sr" "$TMP/sra.json" 2>/dev/null || continue
    jq -e --arg i "$_sr" --arg u "$_su" '.id == $i and .state == "running" and .updatedAt == $u' "$TMP/sra.json" >/dev/null 2>&1 || continue
    ask_add "$(jq -nc --arg s "$_ss" --arg r "$_sr" '{slice: $s, kind: "stranded", run: $r,
      step: "no walker drives this running run; cancel it, and the cycle reconciles its terminal state"}')"
  done < "$TMP/strand"
}
# ghr <out> <api path...>: a GitHub read; 0 ok, 4 not found, else unreachable.
ghr() {
  _o="$1"; shift
  if (cd "$TMP" && gh api "$@") > "$_o" 2> "$TMP/gh.err"; then
    arb_strict_json "$_o" || unreachable "GitHub $1 (not JSON)"
    return 0
  fi
  grep -q 'HTTP 404' "$TMP/gh.err" && return 4
  unreachable "GitHub $1"
}
# eng_kids <parent> <out>: every child row of <parent>, paged to completion
# (500 a page, at most 20 pages), checked to be that parent's, ids unique.
eng_kids() {
  echo '[]' > "$2"; _off=0
  while :; do
    eng "/instances?parent=$1&limit=500&offset=$_off&includeDismissed=true" "$TMP/page.json" || unreachable "children of $1"
    jq -e 'type == "array" and length <= 500' "$TMP/page.json" >/dev/null 2>&1 || unreachable "children of $1"
    jq -s '.[0] + .[1]' "$2" "$TMP/page.json" > "$TMP/pages.json" && mv "$TMP/pages.json" "$2" || fail "cannot page a list"
    [ "$(jq length "$TMP/page.json")" -eq 500 ] || break
    _off=$((_off + 500))
    [ "$_off" -lt 10000 ] || unreachable "children of $1 (too many)"
  done
  jq -e --arg p "$1" '([.[].id] | length == (unique | length))
        and all(.[]; type == "object" and (.id | type) == "string" and (.workflowName | type) == "string"
                     and .parentInstanceId == $p)' "$2" >/dev/null 2>&1 || unreachable "children of $1"
}
UUID_ERE='[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}'
SHA_ERE='[0-9a-f]{40}'
isv() { arb_isx "$1" "$2"; }

# read_tip: the epic branch tip. The branch is protected (no force push), so
# a later read only moves forward: an ancestor of an earlier tip stays one.
# The branch as a URL path: each segment percent-encoded (the name itself is
# kept for identity checks and refspecs).
EBR_PATH="$(jq -rn --arg b "$EBR" '$b | split("/") | map(@uri) | join("/")')" || fail "cannot encode the epic branch"
read_tip() {
  _rc=0; ghr "$TMP/tip.json" "repos/$REPO/git/ref/heads/$EBR_PATH" || _rc=$?
  [ "$_rc" -eq 0 ] || fail "the epic branch $EBR does not exist"
  TIP="$(jq -r 'if .object.type == "commit" then .object.sha else "" end' "$TMP/tip.json")"
  isv "$TIP" "$SHA_ERE" || unreachable "the epic branch tip"
}
read_tip
TIP_READS=1

# on_branch <sha>: 0 when <sha> is an ancestor of (or equal to) the tip. A
# miss re-reads the tip (at most 8 reads a cycle; then a read error): a merge
# seen merged may postdate the last tip read.
on_branch() {
  _ob "$1" && return 0
  [ "$TIP_READS" -lt 8 ] || unreachable "the epic branch tip keeps moving"
  TIP_READS=$((TIP_READS + 1)); read_tip
  _ob "$1"
}
# Only a valid comparison decides: a 404 or an answer of another shape is a
# read error, never proof that <sha> is off the branch.
_ob() {
  ghr "$TMP/cmp.json" "repos/$REPO/compare/$1...$TIP" || unreachable "comparing $1 with the tip"
  _cs="$(jq -r 'if type == "object" then (.status // "") else "" end' "$TMP/cmp.json")"
  case "$_cs" in
    ahead|identical) return 0 ;;
    behind|diverged) return 1 ;;
    *) unreachable "comparing $1 with the tip (unexpected answer)" ;;
  esac
}

# plans_scoped <merge sha>: 0 when the merge changed only the epic's slice
# directory (names and previous names) against its first parent, the tip it
# landed on.
plans_scoped() {
  ghr "$TMP/mc.json" "repos/$REPO/git/commits/$1" || unreachable "the plans merge commit"
  _p0="$(jq -r '.parents[0].sha // ""' "$TMP/mc.json")"
  isv "$_p0" "$SHA_ERE" || unreachable "the plans merge commit's parent"
  ghr "$TMP/md.json" "repos/$REPO/compare/$_p0...$1" || unreachable "the plans merge diff"
  jq -e '(.files | type) == "array"' "$TMP/md.json" >/dev/null 2>&1 || unreachable "the plans merge diff (shape)"
  jq -e --arg d "docs/slices/$EPIC/" '(.files | length) < 300
        and all(.files[]; (.filename | startswith($d)) and ((.previous_filename // $d) | startswith($d)))' "$TMP/md.json" >/dev/null 2>&1
}
# foreign_plans <merge sha>: a plans merge that landed out of scope, or off
# the branch; the blocker is durable and only a new generation clears it.
# [answered sha]: both kept when GitHub's merge answer and its record differ.
foreign_plans() {
  # The answer GitHub gave the send is kept whichever path found the
  # landing: the argument when the caller has it, else the recorded intent's.
  # The settlement is archived in merge_history (kept by every approval)
  # before the plans record or its intent can be dropped.
  st --arg m "$1" --arg a "${2:-}" --arg n "$NOW" '(if $a != "" then $a else (.plans.merging.merged // "") end) as $ans
     | .merge_history = ((.merge_history // []) + [(.plans.merging // {}) + {generation: .generation, target: "plans",
         outcome: "foreign_merge", merge_commit: (if $m == "" then null else $m end),
         answered_sha: (if $ans == "" then null else $ans end), settled_at: $n}])
     | .plans.status = "changed" | .plans.blocker = "foreign_merge" | .plans.merge_commit = $m
     | (if $ans != "" then .plans.merge_answer = $ans else . end) | .plans.merging = null'
  commit_settled plans; out stuck plans_foreign_merge
}
# plans_landed <pr json>: the plans PR shows a merge, on whichever read first
# saw it (reconciliation, the merge preflight, the read after a refused
# send): settled from that record, never left for a later read that could
# fail. Merged when it is the approved commit on the epic branch, in scope,
# at the SHA any answer recorded; otherwise foreign_merge (which stops).
plans_landed() {
  [ "$1" = "$TMP/ppr.json" ] || cp "$1" "$TMP/ppr.json" || fail "cannot hold the PR record"
  _mc="$(jq -r '.merge_commit_sha // ""' "$TMP/ppr.json")"
  isv "$_mc" "$SHA_ERE" || unreachable "the plans PR merge commit"
  pr_is "$TMP/ppr.json" "$PCOMMIT" "$PBR" merged || foreign_plans "$_mc"
  # A merge the dispatcher's own PUT confirmed must be that merge.
  _cf="$(jq -r '.plans.merging.merged // ""' "$TMP/st.json")"
  if [ -n "$_cf" ] && [ "$_cf" != "$_mc" ]; then foreign_plans "$_mc" "$_cf"; fi
  on_branch "$_mc" || foreign_plans "$_mc"
  # The same landing check as an answered merge.
  plans_scoped "$_mc" || foreign_plans "$_mc"
  text_seen "$TMP/ppr.json" .plans
  # Owner merge: no intent, or one never sent (true); a sent one whose
  # answer was lost cannot tell the two actors apart (null).
  _own="$(jq -r --arg h "$PCOMMIT" 'if .plans.merging.merged != null or .plans.merging.answered == true then "false"
             elif .plans.merging.head == $h and .plans.merging.sent == true then "null" else "true" end' "$TMP/st.json")"
  st --arg m "$_mc" --argjson o "$_own" \
    '.plans.status = "merged" | .plans.merge_commit = $m | .plans.merging = null | .plans.owner_merge = $o'
  commit_settled plans
}
# seen_landing <kind> <slice or ""> <pr json> <head> <head ref>: a merge
# path read (the preflight, the read after a refused send) shows the PR
# merged: settled from that very record (landed / plans_landed), so a later
# 404 cannot lose it. The plans then wait for the next cycle; a slice is done
# for this cycle (1).
seen_landing() {
  if [ "$1" = plans ]; then plans_landed "$3"; save; out wait merge_reconcile; fi
  cp "$3" "$TMP/spr.json" || fail "cannot hold the PR record"
  landed "$2" "$4" "$5"; save; return 1
}
# sent_wait <record path>: a sent intent whose PR GitHub still shows open
# and unmerged. 0 while it waits; 1 once settled as not merged (six
# consecutive cycles open after an unanswered send: the intent goes and a
# fresh send may follow); 2 when GitHub answered merged but six cycles later
# still does not show it.
# Only an explicitly open, unmerged record (<open> = open) extends the open
# streak `waits`; a closed or missing one breaks it and extends `nonopen`,
# and six of those in a row return 3 (unresolved: for the owner, the intent
# kept). The owner settles it on GitHub: merging the PR records it merged;
# reopening it lets six open reads settle it as not merged (the intent goes,
# so a waiting replan can then apply).
sent_wait() {
  if [ "$2" != open ]; then
    # Consecutive, as the open streak: after a read-error cycle it restarts.
    if [ "$(jq -r '.unreachable // 0' "$TMP/st0.json")" -gt 0 ]; then
      st "$1.merging.waits = 0 | $1.merging.nonopen = 1"
    else
      st "$1.merging.waits = 0 | $1.merging.nonopen = ([($1.merging.nonopen // 0) + 1, 6] | min)"
    fi
    [ "$(jq -r "$1.merging.nonopen" "$TMP/st.json")" -ge 6 ] && return 3
    return 0
  fi
  st "$1.merging.nonopen = 0"
  # Consecutive: a previous cycle that ended in a read error (the committed
  # count is non-zero) could not see the PR, so the streak starts again.
  if [ "$(jq -r '.unreachable // 0' "$TMP/st0.json")" -gt 0 ]; then
    st "$1.merging.waits = 1"
  else
    st "$1.merging.waits = ([($1.merging.waits // 0) + 1, 6] | min)"
  fi
  [ "$(jq -r "$1.merging.waits" "$TMP/st.json")" -ge 6 ] || return 0
  [ "$(jq -r "$1.merging.merged // \"\"" "$TMP/st.json")" = "" ] && [ "$(jq -r "$1.merging.answered // false" "$TMP/st.json")" != true ] || return 2
  st "$1.merging = null"; return 1
}
# foreign_slice <slice> <merge commit GitHub shows, or "">: blocked
# foreign_merge; the evidence (that commit, and the SHA a send was answered
# with) moves to `.foreign`, and is archived in merge_history (kept by every
# approval) with the intent, before the intent is cleared.
foreign_slice() {
  st --arg s "$1" --arg m "$2" --arg n "$NOW" '
    .slices[$s].foreign = {merge_commit: (if $m == "" then null else $m end), answered: (.slices[$s].merging.merged // null),
                           confirmed: (.slices[$s].merging.answered // false)}
    | .merge_history = ((.merge_history // []) + [(.slices[$s].merging // {}) + {generation: .generation, target: $s,
        outcome: "foreign_merge", merge_commit: .slices[$s].foreign.merge_commit, answered_sha: .slices[$s].foreign.answered,
        settled_at: $n}])'
  set_slice "$1" blocked foreign_merge "| .merging = null"
}
# pr_open <pr json>: GitHub shows it open and unmerged.
pr_open() { jq -e '.state == "open" and .merged_at == null' "$1" >/dev/null 2>&1; }

# text_seen <pr json> <record path>: a merged PR whose text no longer hashes
# to the redaction-bound text of the (one) send is recorded.
text_seen() {
  _bt="$(jq -r "$2.merging.text // \"\"" "$TMP/st.json")"
  [ -z "$_bt" ] || [ "$(pr_text "$1")" = "$_bt" ] || st "$2.text_changed = true"
}

# pr_view <n> <out>: the PR's own record (pulls API), or 4.
pr_view() {
  _rc=0; ghr "$2" "repos/$REPO/pulls/$1" || _rc=$?
  [ "$_rc" -eq 0 ] || return "$_rc"
  # Merge evidence is explicit: a record without merged_at (null or a
  # time) proves neither merged nor unmerged, and is a read error.
  jq -e '(.number | type) == "number" and (.head.sha | type) == "string" and (.base.ref | type) == "string"
         and (.head.ref | type) == "string" and (.state | type) == "string"
         and has("merged_at") and (.merged_at == null or (.merged_at | type) == "string")' "$2" >/dev/null 2>&1 ||
    unreachable "pull $1 (unexpected shape)"
}
# pr_is <pr json> <head sha> <head ref> <open|merged>: the PR is this repo's
# head ref at that head, on the epic branch, open or merged.
pr_is() {
  jq -e --arg b "$EBR" --arg h "$2" --arg r "$REPO" --arg hb "$3" --arg w "$4" '.base.ref == $b and .head.sha == $h
        and .head.repo.full_name == $r and .base.repo.full_name == $r and .head.ref == $hb
        and (if $w == "open" then .state == "open" and .merged_at == null else .merged_at != null end)' "$1" >/dev/null 2>&1
}

# pr_text <pr json>: the PR's title and body bound as books.yml binds them:
# the SHA-256 of the lines "<sha256 of the title>" and "<sha256 of the body
# ("" when none)>".
pr_text() {
  _th="$(jq -j '.title // ""' "$1" | sha256sum | cut -d' ' -f1)" && _bh="$(jq -j '.body // ""' "$1" | sha256sum | cut -d' ' -f1)" &&
    printf '%s\n%s\n' "$_th" "$_bh" | sha256sum | cut -d' ' -f1
}

# set_slice <id> <status> <blocker or ""> [extra jq assignments]
set_slice() {
  st --arg s "$1" --arg t "$2" --arg b "$3" --arg n "$NOW" \
    ".slices[\$s] |= (.status = \$t | .blocker = (if \$b == \"\" then null else \$b end) | .changed_at = \$n ${4:-})"
}

# owner_merge is a hint, never carried over: every hint is dropped here and
# re-derived in step 3 by an owner-mode cycle whose preflight passes, so no
# early return (a sweep, a reconcile, a wait) can leave a stale one.
st '.slices |= map_values(if .blocker == "owner_merge" then .blocker = null else . end)'

# resolve_check <intent path> <request>: the request names the recorded
# intent (its id, PR and head) and GitHub's record bears out its outcome:
# not_merged, the PR shown and not merged; unknown, the PR not shown at all
# (404; the orchestrator writes it only on the owner's instruction). Sets RCV
# to applied, stale, invalid or landed: the verification read shows the PR
# merged ($TMP/rpr.json), which the caller settles through the normal
# landing checks before the request goes (stale), so a landing seen only on
# this read is never lost. It runs in the cycle's own shell (never a
# command substitution), so a read error ends the cycle unreachable and the
# request stays unconsumed.
resolve_check() {
  jq -e '(.intent_id | type) == "string" and (.pr | type) == "number" and (.head | type) == "string"
         and (.outcome | IN("not_merged", "unknown"))' "$2" >/dev/null 2>&1 || { RCV=invalid; return 0; }
  jq -e --slurpfile r "$2" "$1 as \$m | \$m != null and \$m.sent == true and \$m.id == \$r[0].intent_id
          and \$m.pr == \$r[0].pr and \$m.head == \$r[0].head" "$TMP/st.json" >/dev/null 2>&1 || { RCV=stale; return 0; }
  _rcr=0; pr_view "$(jq -r .pr "$2")" "$TMP/rpr.json" || _rcr=$?
  case "$(jq -r .outcome "$2"):$_rcr" in
    not_merged:0|unknown:0)
      if jq -e '.merged_at != null' "$TMP/rpr.json" >/dev/null; then RCV=landed
      elif [ "$(jq -r .outcome "$2")" = not_merged ]; then RCV=applied; else RCV=stale; fi ;;
    unknown:4) RCV=applied ;;
    *) RCV=stale ;;
  esac
}

# --- 2a'. launch helpers, and the late children of open fences ----------------------
# sf <id> <jq expr>: a field of a slice's state.
sf() { jq -r --arg s "$1" ".slices[\$s] | $2" "$TMP/st.json"; }
# consume <id> <result>: the request's result, in the same replacement as its
# transition.
consume() { st --arg i "$1" --arg r "$2" '.consumed += [{id: $i, result: $r}]'; }
# tok_held <token> [any|unbound]: admission holds a reservation for the token or its review
# (a crash between admission and reserved=true): such a launch is resumed,
# never withdrawn, so no reservation is orphaned.
tok_held() {
  _rc=0; arb_adm_holds "$TR/arb-admission.json" "$(jq -nc --arg t "$1" '[$t]')" "${2:-any}" || _rc=$?
  [ "$_rc" -ne 2 ] || unreachable "the admission record"
  return "$_rc"
}
# kid_match <spawner> <slug> <token>: the ARB-slice children of the spawner
# whose slug and arb_launch are the launch's: KM_N of them, the last KM_ID
# (its PR, KM_PR), and KM_PRS: [{child, pr}] for every match that reports a
# PR number in range (1..999999999, as for running children).
kid_match() {
  eng_kids "$1" "$TMP/kids.json"
  KM_ID=""; KM_N=0; KM_IDS="[]"; KM_PR=null; KM_PRS="[]"
  for _c in $(jq -r '.[] | select(.workflowName == "ARB-slice") | .id' "$TMP/kids.json"); do
    isv "$_c" "$UUID_ERE" || unreachable "a child id"
    eng "/instances/$_c/variables" "$TMP/kv.json" || unreachable "child $_c variables"
    if jq -e --arg s "$2" --arg t "$3" 'type == "object" and .slug == $s and .arb_launch == $t' "$TMP/kv.json" >/dev/null 2>&1; then
      KM_ID="$_c"; KM_N=$((KM_N + 1)); KM_IDS="$(printf '%s' "$KM_IDS" | jq -c --arg c "$_c" '. + [$c]')"
      KM_PR="$(jq -c '.finalize.pr_number | if type == "number" and . == floor and . >= 1 and . < 1000000000 then . else null end' "$TMP/kv.json" 2>/dev/null)" || KM_PR=null
      [ "$KM_PR" = null ] || KM_PRS="$(printf '%s' "$KM_PRS" | jq -c --arg c "$_c" --argjson p "$KM_PR" '. + [{child: $c, pr: $p}]')"
    fi
  done
}
# branch_list <branch>: GitHub's PRs for an attempt branch, this
# repository's head only. Every row must be classifiable first (a number, a
# state, a head with its ref and its repository or null for a deleted fork);
# one that is not makes the whole answer unreadable. BPR: the number when there is exactly one (any
# state), else null (a child is never credited with one of several); BOPEN:
# the open ones (a JSON array), reported apart from any attribution. 1 on any
# read error, never a cycle error: the caller keeps discovery open.
branch_list() {
  BPR=null; BOPEN='[]'
  (cd "$TMP" && gh api "repos/$REPO/pulls?head=${REPO%%/*}:$1&state=all&per_page=100") > "$TMP/bpl.json" 2>/dev/null || return 1
  arb_strict_json "$TMP/bpl.json" || return 1
  _bl="$(jq -c --arg b "$1" --arg r "$REPO" '
    if type == "array" and length < 100
       and all(.[]; type == "object" and (.number | type == "number" and . == floor and . >= 1 and . < 1000000000)
               and (.state | type) == "string"
               and (.head | type == "object" and (.ref | type) == "string"
                    and (.repo == null or (.repo | type == "object" and (.full_name | type) == "string"))))
    then [.[] | select(.head.ref == $b and .head.repo != null and .head.repo.full_name == $r)]
      | {one: (if length == 1 then .[0].number else null end), open: ([.[] | select(.state == "open") | .number] | sort)}
    else null end' "$TMP/bpl.json" 2>/dev/null)" || return 1
  [ -n "$_bl" ] && [ "$_bl" != null ] || return 1
  BPR="$(printf '%s' "$_bl" | jq -c .one)" && BOPEN="$(printf '%s' "$_bl" | jq -c .open)" || return 1
}
# disc_add <branch> <child> <slice> <generation>: a terminal child with no
# PR in its output may still have one (its finalize failed after creating
# it, or was cancelled while the create was in flight): discovery for its
# attempt branch opens, once per child. Replans and retries never drop it.
disc_add() {
  st --arg b "$1" --arg c "$2" --arg s "$3" --argjson g "$4" --arg n "$NOW" '
    if any((.discovery // [])[]; .child == $c) then .
    else .discovery = ((.discovery // []) + [{branch: $b, child: $c, slice: $s, generation: $g, since: $n}]) end'
}
# disc_pass: each open discovery reads its branch. What it finds goes to
# every record of that child (the slice, its fence, its leftovers): the one
# PR (where none is recorded yet) and the open ones. It closes once anything
# is found, or 30 minutes after it opened with nothing found on a clean
# read; a read error leaves it as it is. Open ambiguous fences (several
# matching children) have their branch's open PRs brought up to date, with
# no child credited.
disc_pass() {
  for _k in $(jq -r '(.discovery // []) | keys | reverse | .[]' "$TMP/st.json"); do
    _b="$(jq -r --argjson k "$_k" '.discovery[$k].branch' "$TMP/st.json")"
    branch_list "$_b" || continue
    st --argjson k "$_k" --argjson p "$BPR" --argjson o "$BOPEN" --argjson ns "$NOWS" '
      .discovery[$k] as $e
      | def upd: if .child == $e.child then (if $p != null and (.pr // null) == null then .pr = $p else . end) | .open_prs = $o else . end;
      (if $p != null or ($o | length) > 0 then
         .slices |= map_values(if .child == $e.child then (if $p != null and (.observed_pr // null) == null then .observed_pr = $p else . end)
                                                           | .open_prs = $o else . end)
         | .fences = ((.fences // []) | map(upd))
         | .leftovers = ((.leftovers // []) | map(upd))
       else . end)
      | if $p != null or ($o | length) > 0 or ($ns - ($e.since | fromdateiso8601)) >= 1800 then .discovery |= del(.[$k]) else . end'
  done
  for _k in $(jq -r '(.fences // []) | to_entries[] | select(.value.open == true and ((.value.children // []) | length) > 1) | .key' "$TMP/st.json"); do
    branch_list "arb/$(jq -r --argjson k "$_k" '.fences[$k].slug' "$TMP/st.json")" || continue
    st --argjson k "$_k" --argjson o "$BOPEN" '.fences[$k].open_prs = $o'
  done
}
# fence_launch <slice> <blocker>: the launch leaves `launching` without a
# known child (the design, "fence"): its record goes into state.fences, open,
# and the slice is blocked. A fence closes only when its child is known or by
# a close_fence request; a retry or a reapproval never drops it.
# [children JSON] [prs JSON]: the matching children, when more than one
# (ambiguous), and the PRs those already report ([{child, pr}], R3).
fence_launch() {
  st --arg s "$1" --arg b "$2" --argjson g "$GEN" --arg n "$NOW" --argjson ch "${3:-[]}" --argjson ps "${4:-[]}" '
    (.slices[$s]) as $x
    | .fences = ((.fences // []) + [{slice: $s, generation: $g, attempt: $x.attempt, slug: $x.launch.slug,
                                      token: $x.launch.token, spawner: $x.launch.spawner, reserved: $x.launch.reserved,
                                      at: $n, blocker: $b, holds_possible: true, open: true, child: null}
                                     + (if ($ch | length) > 0 then {children: $ch, prs: $ps} else {} end)])
    | .slices[$s] |= (.status = "blocked" | .blocker = $b | .changed_at = $n)'
}
# spawner_ended <id>: the spawning instance is terminal (completed, failed or
# cancelled); 1 when it is not, or when it cannot be read as one.
spawner_ended() {
  [ "$1" = "$SELF" ] && return 1
  eng "/instances/$1" "$TMP/spi.json" || return 1
  jq -e --arg i "$1" '.id == $i and (.state | IN("completed", "failed", "cancelled"))' "$TMP/spi.json" >/dev/null 2>&1
}
STALL_S=1800
# Late children of open fences (the design, "fence"): each cycle looks for the
# fence's child (its slug and token, under its recorded spawner). A unique one
# closes the fence: in the fence's own generation, for the same launch, the
# slice takes it (then reconciled as running below); otherwise the child is
# recorded in the fence and in leftovers, and the current slice is untouched.
# None, or more than one, keeps the fence open.
for _k in $(jq -r '(.fences // []) | to_entries[] | select(.value.open == true) | .key' "$TMP/st.json"); do
  _fsp="$(jq -r --argjson k "$_k" '.fences[$k].spawner' "$TMP/st.json")"
  isv "$_fsp" "$UUID_ERE" || fail "fence $_k has no spawning instance"
  kid_match "$_fsp" "$(jq -r --argjson k "$_k" '.fences[$k].slug' "$TMP/st.json")" "$(jq -r --argjson k "$_k" '.fences[$k].token' "$TMP/st.json")"
  # More than one: the fence stays open, every match recorded.
  if [ "$KM_N" -gt 1 ]; then
    st --argjson k "$_k" --argjson ch "$KM_IDS" --argjson ps "$KM_PRS" '.fences[$k].children = $ch | .fences[$k].prs = $ps'; continue
  fi
  [ "$KM_N" -eq 1 ] || continue
  st --argjson k "$_k" --arg c "$KM_ID" --argjson g "$GEN" --arg n "$NOW" --argjson pr "$KM_PR" '
    .fences[$k] as $f
    | .fences[$k] |= (.open = false | .child = $c | .pr = $pr | .closed_at = $n | .closed_by = "late_child")
    | if $f.generation == $g and (.slices[$f.slice] | . != null and .status == "blocked" and (.launch.token // "") == $f.token)
      then .slices[$f.slice] |= (.status = "running" | .child = $c | .blocker = null | .changed_at = $n)
      else .leftovers = ((.leftovers // []) + [{generation: $f.generation, slice: $f.slice, child: $c, pr: $pr, token: $f.token, at: $n}])
      end'
done
# A late child that went to leftovers (another generation, or a launch since
# replaced) may open its PR after its fence closed: while its PR is unknown
# and the child not terminal, each cycle reads its PR again and records it in
# the fence and in that leftover (R3: a replan reports every PR its children
# left open), never in the current slice. A terminal child's PR, if any, is
# read one last time; then pr_final stops the reads.
for _k in $(jq -r '(.fences // []) | to_entries[]
      | select(.value.open == false and .value.closed_by == "late_child" and (.value.child | type) == "string"
               and .value.pr == null and (.value.pr_final // false) != true) | .key' "$TMP/st.json"); do
  _c="$(jq -r --argjson k "$_k" '.fences[$k].child' "$TMP/st.json")"
  isv "$_c" "$UUID_ERE" || continue
  # The slice took this child (its own launch): reconciled with the slice.
  jq -e --arg c "$_c" 'any(.slices[]; .child == $c)' "$TMP/st.json" >/dev/null && continue
  eng "/instances/$_c" "$TMP/lci.json" || continue
  jq -e --arg i "$_c" '.id == $i' "$TMP/lci.json" >/dev/null 2>&1 || unreachable "child $_c (unexpected row)"
  _fin=false; jq -e '.state | IN("completed", "failed", "cancelled")' "$TMP/lci.json" >/dev/null 2>&1 && _fin=true
  eng "/instances/$_c/variables" "$TMP/lcv.json" || continue
  _lpr="$(jq -c '.finalize.pr_number | if type == "number" and . == floor and . >= 1 and . < 1000000000 then . else null end' "$TMP/lcv.json" 2>/dev/null)" || _lpr=null
  [ -n "$_lpr" ] || _lpr=null
  # Terminal: the engine is read no more, and GitHub's PRs for its branch
  # are looked for (disc_pass), its output's PR or not.
  if [ "$_fin" = true ]; then
    disc_add "arb/$(jq -r --argjson k "$_k" '.fences[$k].slug' "$TMP/st.json")" "$_c" \
      "$(jq -r --argjson k "$_k" '.fences[$k].slice' "$TMP/st.json")" "$(jq -r --argjson k "$_k" '.fences[$k].generation' "$TMP/st.json")"
  fi
  st --argjson k "$_k" --argjson pr "$_lpr" --argjson fin "$_fin" '
    .fences[$k] as $f
    | .fences[$k] |= (.pr = $pr | if $fin then .pr_final = true else . end)
    | .leftovers = ((.leftovers // []) | map(if .token == $f.token and .child == $f.child and .generation == $f.generation
                                               then .pr = $pr else . end))'
done
# close_fence requests from this batch, right after the late-child lookup and
# before anything about the plans can end the cycle (a carried fence closes
# even while the current plans are stopped):
#   {action: close_fence, slice, generation, attempt, token}: closes exactly
#   that open fence (the stalled-launch procedure has run); its generation is
#   the fence's own. No such open fence: stale.
for _f in "$TMP/batch/requests"/*.json; do
  [ -f "$_f" ] || continue
  _id="${_f##*/}"; _id="${_id%.json}"
  arb_strict_json "$_f" || continue
  jq -e 'type == "object" and .action == "close_fence"' "$_f" >/dev/null 2>&1 || continue
  jq -e '(.generation | type) == "number" and .generation >= 1 and .generation == (.generation | floor)
         and (.slice | type) == "string" and (.attempt | type) == "number" and (.token | type) == "string"' "$_f" >/dev/null 2>&1 ||
    { consume "$_id" invalid; continue; }
  _k="$(jq -r --slurpfile r "$_f" '[(.fences // []) | to_entries[]
         | select(.value.open == true and .value.slice == $r[0].slice and .value.generation == $r[0].generation
                  and .value.attempt == $r[0].attempt and .value.token == $r[0].token) | .key] | first // ""' "$TMP/st.json")"
  if [ -z "$_k" ]; then consume "$_id" stale; continue; fi
  st --argjson k "$_k" --arg i "$_id" --arg n "$NOW" '
    .fences[$k] |= (.open = false | .closed_at = $n | .closed_by = $i) | .consumed += [{id: $i, result: "applied"}]'
done
# Requests of another generation than this one (retry, resolve_merge) are
# stale whatever the plans are doing: classified here, before any plans stop
# can end the cycle, so none waits unconsumed behind one (close_fence keeps
# its fence's own generation, above; this generation's requests wait for
# their reconciliation step below).
for _f in "$TMP/batch/requests"/*.json; do
  [ -f "$_f" ] || continue
  _id="${_f##*/}"; _id="${_id%.json}"
  jq -e --arg i "$_id" 'any(.consumed[]; (if type == "object" then .id else . end) == $i)' "$TMP/st.json" >/dev/null && continue
  jq -e --argjson g "$GEN" 'type == "object" and (.action | IN("retry", "resolve_merge"))
         and (.generation | type) == "number" and .generation >= 1 and .generation == (.generation | floor)
         and .generation != $g' "$_f" >/dev/null 2>&1 || continue
  consume "$_id" stale
done
# --- 2b. the plans PR -------------------------------------------------------------
PBR="arb/$EPIC-plans-g$GEN"
# Abandoned by a resolve_merge: nothing for the plans until a replan.
[ "$(jq -r '.plans.status // ""' "$TMP/st.json")" != merge_abandoned ] || out stuck plans_merge_abandoned
# This generation's sent plans merge is settled first, through the PR it was
# sent to (by number), before the superseded-generation sweep and with no
# discovery: a merged record goes on below (PLANS_SENT_N); anything else is
# one observation toward settlement (MERGES).
PLANS_SENT_N=""
if [ "$(jq -r '.plans.status // ""' "$TMP/st.json")" != merged ] && jq -e '.plans.merging.sent == true' "$TMP/st.json" >/dev/null; then
  _n="$(jq -r '.plans.merging.pr | tostring' "$TMP/st.json")"
  _rc=0; pr_view "$_n" "$TMP/ppr.json" || _rc=$?
  if [ "$_rc" -eq 0 ] && jq -e '.merged_at != null' "$TMP/ppr.json" >/dev/null; then
    PLANS_SENT_N="$_n"
  else
    _ob=closed; [ "$_rc" -ne 0 ] || ! pr_open "$TMP/ppr.json" || _ob=open
    _rc=0; sent_wait .plans "$_ob" || _rc=$?
    _swr="$_rc"
    # Unresolved or unconfirmed, once reached, holds until GitHub settles the
    # intent (merged, or six open reads): an observation streak a read error
    # restarted never takes it back, so a matching resolve_merge is checked
    # in every cycle that reaches here.
    case "$_swr" in
      2) st '.plans.merging.unsettled = "unconfirmed"' ;;
      3) st '.plans.merging.unsettled = "unresolved"' ;;
      0) case "$(jq -r '.plans.merging.unsettled // ""' "$TMP/st.json")" in
           unconfirmed) _swr=2 ;; unresolved) _swr=3 ;;
         esac ;;
    esac
    # The plans intent stuck unresolved or unconfirmed: a resolve_merge for
    # the plans in the batch (target "plans", this generation) abandons it:
    # it moves to merge_history (top level, kept across generations) and the plans stop
    # plans_merge_abandoned. Nothing is merged again without a replan.
    _plnd=""
    if [ "$_swr" -eq 2 ] || [ "$_swr" -eq 3 ]; then
      for _f in "$TMP/batch/requests"/*.json; do
        [ -f "$_f" ] && arb_strict_json "$_f" || continue
        jq -e --argjson g "$GEN" '.action == "resolve_merge" and .target == "plans" and .generation == $g' "$_f" >/dev/null 2>&1 || continue
        _id="${_f##*/}"; _id="${_id%.json}"
        resolve_check .plans.merging "$_f"; _v="$RCV"
        # Merged after all: settled below as any merged sent plans PR.
        if [ "$_v" = landed ]; then
          cp "$TMP/rpr.json" "$TMP/ppr.json" || fail "cannot hold the PR record"
          PLANS_SENT_N="$_n"; _plnd=1
          st --arg i "$_id" '.consumed += [{id: $i, result: "stale"}]'
          break
        fi
        if [ "$_v" = applied ]; then
          st --arg i "$_id" --arg n "$NOW" --slurpfile r "$_f" '
            .merge_history = ((.merge_history // []) + [.plans.merging + {generation: .generation, target: "plans",
                               resolved_by: $i, outcome: $r[0].outcome, resolved_at: $n}])
            | .plans |= (.merging = null | .status = "merge_abandoned")
            | .consumed += [{id: $i, result: "applied"}]'
          save; out stuck plans_merge_abandoned
        fi
        st --arg i "$_id" --arg r "$_v" '.consumed += [{id: $i, result: $r}]'
      done
    fi
    [ -n "$_plnd" ] || case "$_swr" in
      0) out wait merge_reconcile ;;
      2) out stuck plans_merge_unconfirmed ;;
      3) out stuck plans_merge_unresolved ;;
    esac
  fi
fi
# An earlier generation's open plans PR (this repo, on the epic branch) is
# closed, one per cycle and as the cycle's only mutation. Not in a cycle that
# is settling this generation's sent plans merge (that comes first), and best
# effort: an unreadable list is retried next cycle.
_k=1
[ -z "$PLANS_SENT_N" ] || _k="$GEN"
# Not while a replan waits: nothing is closed, and an unreadable older PR
# cannot stop the reconciliation below (the late guard covers one queued
# during the sweep).
[ -z "$REPLAN" ] || _k="$GEN"
while [ "$_k" -lt "$GEN" ]; do
  if ! (cd "$TMP" && gh api "repos/$REPO/pulls?head=${REPO%%/*}:arb/$EPIC-plans-g$_k&state=open&per_page=100") > "$TMP/old.json" 2>/dev/null; then
    echo "epic-dispatch: generation $_k plans PRs unreadable; the sweep is retried next cycle" >&2
    _k=$((_k + 1)); continue
  fi
  _old="$(jq -r --arg b "arb/$EPIC-plans-g$_k" --arg e "$EBR" --arg r "$REPO" '
    if type == "array" then [.[] | select(.head.ref == $b and .state == "open" and .base.ref == $e
                                          and .head.repo.full_name == $r) | .number][0] // "" else "" end' "$TMP/old.json")"
  if isv "$_old" '[1-9][0-9]{0,8}'; then
    pr_view "$_old" "$TMP/old1.json" || unreachable "plans PR $_old"
    jq -e --arg b "arb/$EPIC-plans-g$_k" --arg e "$EBR" --arg r "$REPO" '.state == "open" and .merged_at == null
          and .head.ref == $b and .base.ref == $e and .head.repo.full_name == $r' "$TMP/old1.json" >/dev/null 2>&1 ||
      unreachable "plans PR $_old changed while being closed"
    # This cycle ends here, before 2d observes the sent slice merges: their
    # streaks restart (decision 0012 counts consecutive cycles), committed
    # before the write, so a maintenance flag raised during it cannot leave
    # them counting (out could not save them then).
    st '.slices |= map_values(if (.merging.sent // false) == true then .merging.waits = 0 | .merging.nonopen = 0 else . end)'
    save
    # Maintenance last, right before the write.
    [ ! -e "$MAINT" ] || out wait maintenance
    # Closing is idempotent: a lost answer is simply retried next cycle. Any
    # attempt is the cycle's one mutation.
    # A refused or unanswered close counts as a read error (bounded: stuck
    # unreachable after 6).
    (cd "$TMP" && gh api -X PATCH "repos/$REPO/pulls/$_old" -f state=closed) >/dev/null 2>&1 ||
      unreachable "closing the generation $_k plans PR #$_old"
    out wait superseded_plans_closed
  fi
  _k=$((_k + 1))
done

# A foreign plans merge stays stuck until a new generation (which starts a
# fresh plans record).
if [ "$(jq -r '.plans.blocker // ""' "$TMP/st.json")" = foreign_merge ]; then out stuck plans_foreign_merge; fi
if [ "$(jq -r '.plans.status // ""' "$TMP/st.json")" != merged ]; then
  _n="$PLANS_SENT_N"
  if [ -z "$_n" ]; then
    ghr "$TMP/plist.json" "repos/$REPO/pulls?head=${REPO%%/*}:$PBR&state=all&per_page=100" || unreachable "the plans PR list"
    jq -e 'type == "array" and length < 100' "$TMP/plist.json" >/dev/null || unreachable "the plans PR list (shape)"
    _n="$(jq -r --arg b "$PBR" '[.[] | select(.head.ref == $b)] | if length == 1 then .[0].number else "" end' "$TMP/plist.json")"
    _cnt="$(jq -r --arg b "$PBR" '[.[] | select(.head.ref == $b)] | length' "$TMP/plist.json")"
    if [ "$_cnt" -gt 1 ]; then st '.plans.status = "changed"'; save; out stuck plans_pr_changed; fi
    # Not published yet: the publish stage comes first.
    [ -n "$_n" ] || out stuck plans_pr_missing
    pr_view "$_n" "$TMP/ppr.json" || unreachable "the plans PR"
  fi
  # Merged as something other than the approved commit on the epic branch:
  # a foreign landing, recorded durably.
  if jq -e '.merged_at != null' "$TMP/ppr.json" >/dev/null && ! pr_is "$TMP/ppr.json" "$PCOMMIT" "$PBR" merged; then
    _fm="$(jq -r '.merge_commit_sha // ""' "$TMP/ppr.json")"
    isv "$_fm" "$SHA_ERE" || unreachable "the plans PR merge commit"
    foreign_plans "$_fm"
  fi
  if pr_is "$TMP/ppr.json" "$PCOMMIT" "$PBR" open || pr_is "$TMP/ppr.json" "$PCOMMIT" "$PBR" merged; then
    st --argjson n "$_n" --arg c "$PCOMMIT" --arg now "$NOW" \
      '.plans = ((.plans // {}) | .number = $n | .head = $c | .authorised_at = (.authorised_at // $now) | .status = (.status // "open"))'
  else
    st '.plans.status = "changed"'; save; out stuck plans_pr_changed
  fi
  if jq -e '.merged_at != null' "$TMP/ppr.json" >/dev/null; then plans_landed "$TMP/ppr.json"; fi
fi

# --- 2c. launching and running slices -------------------------------------------------
IDS="$(jq -r '.slices[].id' "$TMP/g.json")"
RESUME=""; STALLED=""
for _s in $IDS; do
  if [ "$(sf "$_s" '.status // ""')" = launching ]; then
    _slug="$(sf "$_s" '.launch.slug // ""')"; _sp="$(sf "$_s" '.launch.spawner // ""')"; _tk="$(sf "$_s" '.launch.token // ""')"
    isv "$_sp" "$UUID_ERE" || fail "slice $_s: launching with no recorded spawning instance"
    kid_match "$_sp" "$_slug" "$_tk"
    if [ "$KM_N" -eq 1 ]; then
      set_slice "$_s" running "" "| .child = \"$KM_ID\""
    elif [ "$KM_N" -gt 1 ]; then
      fence_launch "$_s" ambiguous_child "$KM_IDS" "$KM_PRS"
    elif [ "$(sf "$_s" '.launch.reserved')" = false ]; then
      # No start was ever returned for this attempt (S4): the same instance
      # resumes it, unless a replan waits; any other instance never does.
      if [ "$_sp" = "$SELF" ] && [ -z "$REPLAN" ]; then [ -n "$RESUME" ] || RESUME="$_s"
      else fence_launch "$_s" reservation_orphaned; fi
    else
      # L3: a start was returned; the child may still appear. After 30
      # minutes, or at once when the spawner has ended: launch_stalled.
      _age=$(( NOWS - $(jq -r --arg s "$_s" '.slices[$s].launch.at | fromdateiso8601' "$TMP/st.json") ))
      if [ "$_age" -ge "$STALL_S" ] || spawner_ended "$_sp"; then
        fence_launch "$_s" launch_stalled; STALLED="$STALLED $_s"
        ask_add "$(jq -c --arg s "$_s" '.slices[$s] as $x | {slice: $s, kind: "launch_stalled", attempt: $x.attempt,
          token: $x.launch.token, spawner: $x.launch.spawner,
          reserved: $x.launch.reserved,
          step: (if $x.launch.reserved then "follow the stalled-launch procedure (docs/designs/2026-12-03-arb-epic.md) in full: release nothing until the spawner is terminal (a paused spawner is not; it is cancelled only once no other slice runs), a successful walker report from the same runtime lists no walker for it, and a fresh instance_list by parent finds no child with this token; then --sweep, release the review hold first, then the slice hold, then close_fence, then retry"
                 else "follow the stalled-launch procedure (docs/designs/2026-12-03-arb-epic.md): no start was returned for this launch; its holds are released only with a walker report listing no walker for the spawner; then close_fence, then retry" end)}' "$TMP/st.json")"
      else
        st --arg s "$_s" '.slices[$s].blocker = "in_flight"'
      fi
    fi
  fi
  if [ "$(sf "$_s" '.status // ""')" = running ]; then
    _c="$(sf "$_s" '.child // ""')"
    isv "$_c" "$UUID_ERE" || fail "slice $_s: running with no child id"
    eng "/instances/$_c" "$TMP/ci.json" || { set_slice "$_s" blocked child_missing; continue; }
    eng "/instances/$_c/variables" "$TMP/cv.json" || { set_slice "$_s" blocked child_missing; continue; }
    jq -e --arg c "$_c" 'type == "object" and .id == $c and .workflowName == "ARB-slice"
          and (.state | IN("queued", "running", "waiting", "paused", "completed", "failed", "cancelled"))' "$TMP/ci.json" >/dev/null 2>&1 ||
      unreachable "child $_c (unexpected row)"
    jq -e --arg s "$(sf "$_s" '.launch.slug // ""')" 'type == "object" and .slug == $s' "$TMP/cv.json" >/dev/null 2>&1 ||
      { set_slice "$_s" blocked child_mismatch; continue; }
    _st="$(jq -r .state "$TMP/ci.json")"
    _oc="$(jq -r 'if (.outcome | type) == "string" then .outcome else "" end' "$TMP/cv.json")"
    # The PR the child's finalize opened, whatever its outcome: recorded for
    # reporting (leftovers), apart from the merge authorisation (.pr).
    _fpr="$(jq -c '.finalize.pr_number | if type == "number" and . == floor and . >= 1 and . < 1000000000 then . else null end' "$TMP/cv.json" 2>/dev/null)" || _fpr=null
    [ -n "$_fpr" ] || _fpr=null
    # A terminal child may have opened a PR its output does not name (no
    # output, or a replacement its review's finalize created after the
    # slice's first PR was closed): GitHub's PRs for its branch are looked
    # for (disc_pass), whatever the slice settles to. A known PR stays the
    # attribution; discovery adds the open ones.
    if jq -e '.state | IN("completed", "failed", "cancelled")' "$TMP/ci.json" >/dev/null 2>&1; then
      disc_add "arb/$(sf "$_s" '.launch.slug // ""')" "$_c" "$_s" "$GEN"
    fi
    [ "$_fpr" = null ] || st --arg s "$_s" --argjson p "$_fpr" '.slices[$s].observed_pr = $p'
    # The engine's state first: an active child is left alone whatever its
    # outcome variable says, and a cancelled one is failed.
    case "$_st" in
      # A slice run, or its awaited review, paused on its own (this epic run
      # is running, so no cascade): the owner resumes or cancels it.
      paused) ask_add "$(jq -nc --arg s "$_s" --arg r "$_c" '{slice: $s, kind: "paused", run: $r, step: "resume or cancel that run"}')" ;;
      waiting)
        eng_kids "$_c" "$TMP/rk.json"
        for _p in $(jq -r '.[].id' "$TMP/rk.json"); do
          isv "$_p" "$UUID_ERE" || unreachable "a review id"
          # Each child's own row, as every other state the cycle reads.
          eng "/instances/$_p" "$TMP/rki.json" || continue
          if jq -e --arg i "$_p" '.id == $i and .state == "running"' "$TMP/rki.json" >/dev/null 2>&1; then
            stranded_ask "$_s" "$_p" "$TMP/rki.json"; continue
          fi
          jq -e --arg i "$_p" '.id == $i and .state == "paused"' "$TMP/rki.json" >/dev/null 2>&1 || continue
          ask_add "$(jq -nc --arg s "$_s" --arg r "$_p" '{slice: $s, kind: "paused", run: $r, step: "resume or cancel that run"}')"
        done ;;
      running) stranded_ask "$_s" "$_c" "$TMP/ci.json" ;;
      queued) ;;
      cancelled) set_slice "$_s" failed cancelled "| .outcome = \"cancelled\"" ;;
      *)
        # The design's table: terminal approved -> approved; halted or
        # plan_halted -> halted; no outcome (ARB-slice's initial `running`
        # included) -> engine_failed; any other outcome -> failed with it. An
        # engine-failed row is never "terminal approved": engine_failed.
        case "$_st:$_oc" in
          completed:approved)
            _rv="$(jq -r 'if (.review.childInstanceId | type) == "string" then .review.childInstanceId else "" end' "$TMP/cv.json")"
            if isv "$_rv" "$UUID_ERE"; then set_slice "$_s" approved "" "| .outcome = \"approved\" | .review = \"$_rv\""
            else set_slice "$_s" failed no_review "| .outcome = \"approved\""; fi ;;
          *:halted|*:plan_halted) set_slice "$_s" halted "$_oc" "| .outcome = \"$_oc\"" ;;
          *:|*:running|failed:approved) set_slice "$_s" failed engine_failed "| .outcome = \"engine_failed\"" ;;
          *) isv "$_oc" '[a-z_]{1,40}' || _oc=unknown_outcome
             set_slice "$_s" failed "$_oc" "| .outcome = \"$_oc\"" ;;
        esac ;;
    esac
  fi
done
disc_pass
strand_report

# --- the merge rule ------------------------------------------------------------------
# checks <pr json> <head> <authorised_at>: sets CHK (eligible | wait | failed)
# and CHK_IDS (the accepted check-run ids, JSON). Every required check is
# taken from the latest attempt of its own workflow run, by the github-actions
# app, and that run must name this PR on the epic branch: test and
# font-portability from layout.yml on pull_request for this head and branch;
# redaction from books.yml on pull_request_target, bound by exactly one
# arb-redaction notice naming this PR and head. A skipped test counts only
# when the trusted docs-paths.sh classifies the diff docs-only. A failure
# outranks a pending check.
checks() {
  _pr="$(jq -r .number "$1")"; _hb="$(jq -r .head.ref "$1")"; _h="$2"; _since="$3"
  ghr "$TMP/cr.json" "repos/$REPO/commits/$_h/check-runs?per_page=100&filter=latest" || unreachable "check runs"
  jq -e '(.check_runs | type) == "array" and (.check_runs | length) < 100' "$TMP/cr.json" >/dev/null 2>&1 || unreachable "check runs (shape)"
  _F=""; _P=""; CHK_IDS='{}'; CHK_TEXT=""
  for _name in test font-portability redaction; do
    _id="$(jq -r --arg n "$_name" '[.check_runs[] | select(.name == $n and .app.slug == "github-actions")]
             | if length == 1 then (.[0].id | tostring) elif length == 0 then "" else "many" end' "$TMP/cr.json")"
    case "$_id" in
      '') _P=1; continue ;;
      many) _F=1; echo "epic-dispatch: $_name: more than one latest check run" >&2; continue ;;
    esac
    jq -c --arg n "$_name" '.check_runs[] | select(.name == $n and .app.slug == "github-actions")' "$TMP/cr.json" > "$TMP/run1.json"
    _suite="$(jq -r '.check_suite.id' "$TMP/run1.json")"
    ghr "$TMP/wr.json" "repos/$REPO/actions/runs?check_suite_id=$_suite&per_page=10" || unreachable "workflow run of $_name"
    jq -e '(.workflow_runs | length) == 1' "$TMP/wr.json" >/dev/null 2>&1 || { _P=1; continue; }
    jq -c '.workflow_runs[0]' "$TMP/wr.json" > "$TMP/wr1.json"
    if [ "$_name" = redaction ]; then _want='.path == ".github/workflows/books.yml" and .event == "pull_request_target"'
    else _want='.path == ".github/workflows/layout.yml" and .event == "pull_request" and .head_sha == $h and .head_branch == $b'; fi
    jq -e --arg h "$_h" --arg b "$_hb" --argjson p "$_pr" --arg e "$EBR" "($_want)
          and (.pull_requests | type) == \"array\" and (.pull_requests | length) == 1
          and .pull_requests[0].number == \$p and .pull_requests[0].base.ref == \$e" "$TMP/wr1.json" >/dev/null 2>&1 ||
      { _F=1; echo "epic-dispatch: $_name: not from the expected workflow, event and PR" >&2; continue; }
    _rid="$(jq -r .id "$TMP/wr1.json")"; _att="$(jq -r .run_attempt "$TMP/wr1.json")"
    ghr "$TMP/jobs.json" "repos/$REPO/actions/runs/$_rid/attempts/$_att/jobs?per_page=100" || unreachable "jobs of $_name"
    jq -e --arg n "$_name" --arg i "$_id" '[.jobs[] | select(.name == $n)] | length == 1 and (.[0].check_run_url | endswith("/" + $i))' \
      "$TMP/jobs.json" >/dev/null 2>&1 || { _P=1; continue; }
    _con="$(jq -r 'if .status == "completed" then (.conclusion // "") else "pending" end' "$TMP/run1.json")"
    case "$_con" in
      success) ;;
      skipped)
        if [ "$_name" != test ] || ! docs_only "$_pr" "$_h"; then _F=1; continue; fi ;;
      pending) _P=1; continue ;;
      *) _F=1; continue ;;
    esac
    if [ "$_name" = redaction ]; then
      ghr "$TMP/ann.json" "repos/$REPO/check-runs/$_id/annotations?per_page=100" || unreachable "redaction annotations"
      # A full page may hide more: never read as complete.
      jq -e --arg m "pr=$_pr head=$_h text=" 'type == "array" and length < 100 and ([.[] | select(.title == "arb-redaction")]
            | length == 1 and .[0].annotation_level == "notice" and (.[0].message | startswith($m))
            and (.[0].message[($m | length):] | test("\\A[0-9a-f]{64}\\z")))' "$TMP/ann.json" >/dev/null 2>&1 ||
        { _F=1; echo "epic-dispatch: redaction: no single arb-redaction notice for this PR and head" >&2; continue; }
      # The text the scan judged: the PR's title and body as of that run.
      CHK_TEXT="$(jq -r '[.[] | select(.title == "arb-redaction")][0].message | sub("^.* text="; "")' "$TMP/ann.json")"
    fi
    CHK_IDS="$(printf '%s' "$CHK_IDS" | jq -c --arg n "$_name" --arg i "$_id" '.[$n] = ($i | tonumber)')"
  done
  if [ -n "$_F" ]; then CHK="failed"
  elif [ -n "$_P" ]; then
    _t="$(jq -rn --arg t "$_since" '$t | fromdateiso8601')" || fail "a malformed authorised time"
    if [ $((NOWS - _t)) -ge 5400 ]; then CHK="failed"; else CHK="wait"; fi
  else CHK="eligible"; fi
}

# docs_only <pr> <head>: the trusted docs-paths.sh, run in the epic's trusted
# repo on the PR head and the tip, says "only".
docs_only() {
  [ -x "$TR/bin/docs-paths.sh" ] || unreachable "the trusted docs-only classifier (not installed)"
  [ ! -e "$MAINT" ] || out wait maintenance
  _er() { GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null GIT_TERMINAL_PROMPT=0 git -C "$ER/repo" \
            -c core.hooksPath=/dev/null -c protocol.allow=never -c protocol.https.allow=always "$@"; }
  _er fetch -q --no-tags --no-auto-maintenance --no-write-fetch-head "$INIT_REPO" "+refs/pull/$1/head:refs/arb/check/head" \
    "+refs/heads/$EBR:refs/arb/check/base" >/dev/null 2>&1 || unreachable "fetching PR $1 for the docs-only check"
  # A head that moved is the PR changing, which the next cycle's identity
  # check routes; a classifier that cannot answer is a read error. Only an
  # answer other than "only" fails the check.
  [ "$(_er rev-parse refs/arb/check/head)" = "$2" ] || unreachable "PR $1 moved during the docs-only check"
  _cls=0; _cv="$(cd "$ER/repo" && GIT_DIR=. GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null "$TR/bin/docs-paths.sh" \
        refs/arb/check/base refs/arb/check/head 2>/dev/null)" || _cls=$?
  case "$_cls:$_cv" in
    0:only) return 0 ;;
    0:mixed|0:none|0:empty) return 1 ;;
    *) unreachable "the docs-only classifier for PR $1" ;;
  esac
}

# receipt <slice>: 0 when the slice's child is still the completed, approved
# ARB-slice of its attempt with this review, the final ARB-review recorded one
# SHA for finalize, the last gates and plan-keep, its gate summary under the
# trusted root passes for that SHA, and a required judge ruled pass with a
# family other than the doer's. Sets RHEAD, RPR.
receipt() {
  _c="$(sf "$1" .child)"; _r="$(sf "$1" .review)"
  isv "$_c" "$UUID_ERE" && isv "$_r" "$UUID_ERE" || return 1
  eng "/instances/$_c" "$TMP/rc.json" || return 1
  eng "/instances/$_c/variables" "$TMP/rcv.json" || return 1
  jq -e --arg c "$_c" '.id == $c and .workflowName == "ARB-slice" and .state == "completed"' "$TMP/rc.json" >/dev/null 2>&1 || return 1
  jq -e --arg s "$(sf "$1" '.launch.slug // ""')" --arg r "$_r" '.slug == $s and .outcome == "approved"
        and .review.childInstanceId == $r' "$TMP/rcv.json" >/dev/null 2>&1 || return 1
  eng_kids "$_c" "$TMP/rk.json"
  jq -e --arg r "$_r" 'any(.[]; .id == $r and .workflowName == "ARB-review")' "$TMP/rk.json" >/dev/null 2>&1 || return 1
  eng "/instances/$_r" "$TMP/ri.json" || return 1
  jq -e --arg r "$_r" '.id == $r and .workflowName == "ARB-review" and .state == "completed"' "$TMP/ri.json" >/dev/null 2>&1 || return 1
  eng "/instances/$_r/variables" "$TMP/rvar.json" || return 1
  RHEAD="$(jq -r 'if .outcome == "approved" and (.finalize.head_sha | type) == "string"
                    and .finalize.head_sha == .gates.head_sha and .finalize.head_sha == ."plan-keep".head_sha
                  then .finalize.head_sha else "" end' "$TMP/rvar.json" 2>/dev/null)" || RHEAD=""
  isv "$RHEAD" "$SHA_ERE" || return 1
  RPR="$(jq -r '.finalize.pr_number | tostring' "$TMP/rvar.json")"
  isv "$RPR" '[1-9][0-9]{0,8}' || return 1
  _run="$(jq -r '.init.run_id // "" | tostring' "$TMP/rvar.json")"
  isv "$_run" '[A-Za-z0-9_-]{8,128}' || return 1
  _ev="$TR/evidence/$_run/$RHEAD"
  [ -f "$_ev/summary.json" ] && [ ! -L "$_ev/summary.json" ] && arb_strict_json "$_ev/summary.json" || return 1
  jq -e --arg h "$RHEAD" --arg r "$_run" '.verdict == "pass" and .partial == false and .head_sha == $h and .run_id == $r
        and (.judge_required | type) == "boolean"' "$_ev/summary.json" >/dev/null 2>&1 || return 1
  if [ "$(jq -r .judge_required "$_ev/summary.json")" = true ]; then
    [ -f "$_ev/judge.json" ] && [ ! -L "$_ev/judge.json" ] && arb_strict_json "$_ev/judge.json" || return 1
    [ -f "$_ev/tamper/findings.json" ] && [ ! -L "$_ev/tamper/findings.json" ] || return 1
    _fs="$(sha256sum < "$_ev/tamper/findings.json" | cut -d' ' -f1)" || return 1
    jq -e --arg h "$RHEAD" --arg fs "$_fs" '
      def fam: (. // "") | tostring | ascii_downcase | gsub("^\\s+|\\s+$"; "");
      .sha == $h and .verdict == "pass" and .findings_sha256 == $fs
      and (.doer_family | fam) != "" and (.judge_family | fam) != "" and (.doer_family | fam) != (.judge_family | fam)' \
      "$_ev/judge.json" >/dev/null 2>&1 || return 1
  fi
  return 0
}

# merge_pr <kind: plans|slice> <slice or ""> <pr> <head> <head ref>: the merge
# through the API with sha pinned, after a committed merging intent, a fresh
# read of the PR's identity and a final maintenance check. 0 with MERGED (the
# merge commit); otherwise the outcome is recorded (or the cycle ends).
# merge_pre <kind> <slice or ""> <pr> <head> <head ref>: the read-only
# preflight of a merge, in both modes: a fresh read of the PR (into
# $TMP/pre.json), its identity, and its text against the one the redaction
# check judged. 0 when it holds; otherwise the outcome is recorded (or the
# cycle ends) and 1.
merge_pre() {
  pr_view "$3" "$TMP/pre.json" || unreachable "PR $3 before its merge"
  # Merged since this cycle's reconciliation read it (an owner's merge of
  # the authorised head, or another landing): nothing is sent, and the
  # landing is settled from this read (its identity, SHA and ancestry).
  if jq -e '.merged_at != null' "$TMP/pre.json" >/dev/null 2>&1; then
    seen_landing "$1" "$2" "$TMP/pre.json" "$4" "$5"; return 1
  fi
  if ! pr_is "$TMP/pre.json" "$4" "$5" open || [ "$(pr_text "$TMP/pre.json")" != "$CHK_TEXT" ]; then
    # Moved, retargeted, or its text edited since the redaction check judged it.
    if [ "$1" = plans ]; then st '.plans.status = "changed"'; out stuck plans_pr_changed; fi
    set_slice "$2" blocked pr_changed; return 1
  fi
  return 0
}

# owner_ready <kind> <slice or ""> <pr> <head> <head ref> (--merges owner):
# the same preflight; a draft waits; a PR GitHub already shows behind, or conflicted,
# goes to sync, as a refused send would. 0 when the PR can be handed to the owner.
owner_ready() {
  merge_pre "$@" || return 1
  if jq -e '.mergeable_state == "behind"' "$TMP/pre.json" >/dev/null; then
    if [ "$1" = plans ]; then out stuck plans_needs_sync; fi
    set_slice "$2" needs_sync behind; return 1
  fi
  # A draft cannot be merged; it is rechecked next cycle, other slices go on.
  if jq -e '.draft == true' "$TMP/pre.json" >/dev/null; then
    if [ "$1" = plans ]; then out wait plans_draft; fi
    return 1
  fi
  # A confirmed conflict: the owner could not merge it either; a sync must.
  if jq -e '.mergeable_state == "dirty" or .mergeable == false' "$TMP/pre.json" >/dev/null; then
    if [ "$1" = plans ]; then out stuck plans_conflict; fi
    set_slice "$2" needs_sync conflict; return 1
  fi
  return 0
}

merge_pr() {
  merge_pre "$@" || return 1
  # The intent, then (after a maintenance check) its `sent` mark: an intent
  # never sent is no proof the dispatcher merged.
  _m='.plans.merging'; [ "$1" = plans ] || _m=".slices[\"$2\"].merging"
  # A sent intent is never sent again (MERGES): only GitHub's record
  # resolves it. Callers never reach here with one; this is the backstop.
  if jq -e "$_m.sent == true" "$TMP/st.json" >/dev/null 2>&1; then out wait merge_reconcile; fi
  _mid="$(arb_new_uuid)" || fail "cannot make a merge intent id"
  st --arg h "$4" --arg n "$NOW" --argjson p "$3" --arg t "$CHK_TEXT" --arg i "m-$_mid" "$_m = {id: \$i, at: \$n, head: \$h, pr: \$p, sent: false, text: \$t}"
  save
  [ ! -e "$MAINT" ] || out wait maintenance
  st "$_m.sent = true"
  save
  [ ! -e "$MAINT" ] || out wait maintenance
  # The merge commit's text is fixed here, never GitHub's default from the
  # PR's (editable) title: the head ref is the identity-checked one.
  _put=0
  (cd "$TMP" && gh api -X PUT "repos/$REPO/pulls/$3/merge" -f sha="$4" -f merge_method=merge \
        -f commit_title="Merge pull request #$3 from $5" -f commit_message="") > "$TMP/m.json" 2> "$TMP/m.err" || _put=$?
  # An affirmative answer is kept, with its SHA when it carries a
  # well-formed one, in ONE write before anything else is read: a merge
  # GitHub said it made is never sent again, six open reads make it
  # merge_unconfirmed (sent_wait), and a landing at another SHA is foreign.
  if [ "$_put" -eq 0 ] && jq -e '.merged == true' "$TMP/m.json" >/dev/null 2>&1; then
    MERGED="$(jq -r '.sha | if type == "string" then . else "" end' "$TMP/m.json" 2>/dev/null)" || MERGED=""
    if isv "$MERGED" "$SHA_ERE"; then st --arg x "$MERGED" "$_m.answered = true | $_m.merged = \$x"
    else st "$_m.answered = true"; fi
    save record
    isv "$MERGED" "$SHA_ERE" || unreachable "the merge answer"
    # Merged where? GitHub's record, and the epic branch, decide. A record
    # that does not show the merge yet is inconclusive: the answer is kept
    # and the next cycle reconciles.
    pr_view "$3" "$TMP/done.json" || unreachable "PR $3 after its merge"
    if jq -e '.merged_at == null' "$TMP/done.json" >/dev/null; then out wait merge_reconcile; fi
    # A merged record without a well-formed merge commit is inconclusive (a
    # read error, the answer kept), never evidence of a foreign merge.
    isv "$(jq -r '.merge_commit_sha // ""' "$TMP/done.json")" "$SHA_ERE" || unreachable "PR $3 merge commit (missing)"
    if pr_is "$TMP/done.json" "$4" "$5" merged && [ "$(jq -r .merge_commit_sha "$TMP/done.json")" = "$MERGED" ] &&
       on_branch "$MERGED"; then
      # Detected, not prevented (see RESIDUAL): text edited after the last
      # read is recorded; a plans merge must have changed only the slice
      # directory against the tip it landed on.
      # This send's own authorised text, not any earlier send's.
      [ "$(pr_text "$TMP/done.json")" = "$CHK_TEXT" ] || st "${_m%.merging}.text_changed = true"
      if [ "$1" = plans ]; then plans_scoped "$MERGED" || foreign_plans "$MERGED"; fi
      return 0
    fi
    if [ "$1" = plans ]; then foreign_plans "$(jq -r '.merge_commit_sha // ""' "$TMP/done.json")" "$MERGED"; fi
    foreign_slice "$2" "$(jq -r '.merge_commit_sha // ""' "$TMP/done.json")"; commit_settled "$2"; return 1
  fi
  MERGED=""
  # No definite refusal (no answer, or a server error): the sent intent
  # stays whatever the PR now shows, and reconciliation resolves it.
  grep -qE 'HTTP 4[0-9][0-9]' "$TMP/m.err" || unreachable "the merge of PR $3 (no answer)"
  # Refused: GitHub's fresh record of the PR decides what follows.
  pr_view "$3" "$TMP/after.json" || unreachable "PR $3 after a merge attempt"
  # Merged after all: settled from this read, the intent with it.
  if jq -e '.merged_at != null' "$TMP/after.json" >/dev/null; then
    seen_landing "$1" "$2" "$TMP/after.json" "$4" "$5"; return 1
  fi
  # Not explicitly open (closed): the intent stays for reconciliation.
  pr_open "$TMP/after.json" || unreachable "the merge of PR $3 (refused, PR not open)"
  if ! pr_is "$TMP/after.json" "$4" "$5" open; then
    if [ "$1" = plans ]; then st '.plans.status = "changed" | .plans.merging = null'; out stuck plans_pr_changed; fi
    set_slice "$2" blocked pr_changed "| .merging = null"; return 1
  fi
  # Refused, with the PR shown open and behind afterwards: this, the only
  # send, merged nothing.
  if jq -e '.mergeable_state == "behind"' "$TMP/after.json" >/dev/null; then
    if [ "$1" = plans ]; then st '.plans.merging = null'; out stuck plans_needs_sync; fi
    set_slice "$2" needs_sync behind "| .merging = null"; return 1
  fi
  # A definite refusal of an unchanged, still open PR: the send merged
  # nothing, the intent goes, and the refusal counts as a read error.
  st "$_m = null"
  save
  unreachable "the merge of PR $3 (refused)"
}

# --- 2d. sent slice merges, settled from the PR they were sent to -----------------
# Whatever the slice's status: merged (checked) settles it merged or foreign;
# anything else (open, edited, closed, missing) is one observation toward
# settlement (MERGES). A settled foreign merge keeps its evidence in
# `.foreign`, outside the intent.
for _s in $IDS; do
  [ "$(sf "$_s" '.merging.sent // false')" = true ] || continue
  _pr="$(sf "$_s" .merging.pr)"; _h="$(sf "$_s" .merging.head)"; _hb="arb/$(sf "$_s" '.launch.slug')"
  _rc=0; pr_view "$_pr" "$TMP/spr.json" || _rc=$?
  if [ "$_rc" -eq 0 ] && jq -e '.merged_at != null' "$TMP/spr.json" >/dev/null; then
    _mc="$(jq -r '.merge_commit_sha // ""' "$TMP/spr.json")"
    # Merged with no well-formed merge commit: inconclusive, the intent kept.
    isv "$_mc" "$SHA_ERE" || unreachable "slice $_s PR merge commit (missing)"
    _cf="$(sf "$_s" '.merging.merged // ""')"
    if pr_is "$TMP/spr.json" "$_h" "$_hb" merged && isv "$_mc" "$SHA_ERE" && { [ -z "$_cf" ] || [ "$_cf" = "$_mc" ]; } &&
       on_branch "$_mc"; then
      text_seen "$TMP/spr.json" ".slices[\"$_s\"]"
      _own="$(sf "$_s" 'if .merging.merged != null or .merging.answered == true then "false" else "null" end')"
      set_slice "$_s" merged "" "| .merge_commit = \"$_mc\" | .merging = null | .owner_merge = $_own"
    else
      foreign_slice "$_s" "$_mc"
    fi
    commit_settled "$_s"
    continue
  fi
  _ob=closed; [ "$_rc" -ne 0 ] || ! pr_open "$TMP/spr.json" || _ob=open
  _rc=0; sent_wait ".slices[\"$_s\"]" "$_ob" || _rc=$?
  case "$_rc" in
    2) set_slice "$_s" blocked merge_unconfirmed ;;
    3) set_slice "$_s" blocked merge_unresolved ;;
  esac
done
OBSERVED_2D=1

# landed <slice> <head> <branch>: the slice's PR, read into $TMP/spr.json,
# shows a merge. Merged when it is the authorised head on the epic branch
# (and the merge commit any sent intent recorded); otherwise foreign_merge.
# Handled before anything else read about the PR (its checks, a receipt),
# wherever the landing is first seen.
landed() {
  _mc="$(jq -r '.merge_commit_sha // ""' "$TMP/spr.json")"
  isv "$_mc" "$SHA_ERE" || unreachable "slice $1 PR merge commit (missing)"
  _cf="$(sf "$1" '.merging.merged // ""')"
  if pr_is "$TMP/spr.json" "$2" "$3" merged && isv "$_mc" "$SHA_ERE" && { [ -z "$_cf" ] || [ "$_cf" = "$_mc" ]; } &&
     on_branch "$_mc"; then
    text_seen "$TMP/spr.json" ".slices[\"$1\"]"
    _own="$(jq -r --arg s "$1" --arg h "$2" 'if .slices[$s].merging.merged != null or .slices[$s].merging.answered == true then "false"
               elif .slices[$s].merging.head == $h and .slices[$s].merging.sent == true then "null" else "true" end' "$TMP/st.json")"
    set_slice "$1" merged "" "| .merge_commit = \"$_mc\" | .merging = null | .owner_merge = $_own"
  else
    foreign_slice "$1" "$_mc"
  fi
  commit_settled "$1"
}


# --- 2e. approved slices: their authorisation, and merges GitHub shows ------------
for _s in $IDS; do
  [ "$(sf "$_s" '.status')" = approved ] || continue
  # A sent merge is settled above, never here.
  [ "$(sf "$_s" '.merging.sent // false')" != true ] || continue
  if [ "$(sf "$_s" '.head // ""')" = "" ]; then
    if receipt "$_s"; then
      set_slice "$_s" approved "" "| .head = \"$RHEAD\" | .pr = $RPR | .authorised_at = \"$NOW\""
    else
      set_slice "$_s" blocked no_receipt; continue
    fi
  fi
  _pr="$(sf "$_s" .pr)"; _h="$(sf "$_s" .head)"; _hb="arb/$(sf "$_s" '.launch.slug')"
  _rc=0; pr_view "$_pr" "$TMP/spr.json" || _rc=$?
  [ "$_rc" -eq 0 ] || { set_slice "$_s" blocked pr_changed; continue; }
  if jq -e '.merged_at != null' "$TMP/spr.json" >/dev/null; then landed "$_s" "$_h" "$_hb"; continue; fi
  pr_is "$TMP/spr.json" "$_h" "$_hb" open || set_slice "$_s" blocked pr_changed
done

# A launch that stalled this cycle stops it (the design, L3): the fence is
# committed and the run ends stuck; a successor continues the epic and sees
# the slice blocked launch_stalled until the stalled-launch procedure. The
# stop comes after every sent merge and approved slice was reconciled (2d,
# 2e), so a sibling's stall never skips an intent's observation and the
# non-open streak stays consecutive (decision 0012).
if [ -n "$STALLED" ]; then save; out stuck launch_stalled; fi

# --- 2f. requests (after the children and merges are reconciled) -----------------
# From this invocation's batch only (S8). Each request names its generation;
# one for another generation is consumed as stale. close_fence requests
# (which name their fence's own generation) are applied earlier, in 2a', so
# a retry in the same batch sees the fence closed.
#   {action: retry, slice, generation, expect: {attempt, status}}: a new
#     attempt, from failed, blocked, ci_failed or needs_sync. It waits,
#     unconsumed, while the slice has a sent merge intent, an open fence, or
#     an unbound admission hold for its launch's token.
#   {action: close_fence, slice, generation, attempt, token}: closes exactly
#     that open fence (the stalled-launch procedure has run).
#   {action: resolve_merge, ...}: see the merge section.
#   {action: replan, generation}: left for the run's route step.
# Anything else, or a malformed request, is consumed as invalid. An id is
# never applied twice: its result goes into consumed in the same replacement
# as its transition. A retried contract slice goes back to `contract`.
req_ids() {
  for _f in "$TMP/batch/requests"/*.json; do
    [ -f "$_f" ] || continue
    _i="${_f##*/}"; _i="${_i%.json}"
    _a=""; if arb_strict_json "$_f"; then _a="$(jq -r 'if type == "object" and (.action | type) == "string" then .action else "" end' "$_f")"; fi
    if [ "$_a" = close_fence ]; then printf '0 %s\n' "$_i"; else printf '1 %s\n' "$_i"; fi
  done | sort | cut -d' ' -f2
}
# resolve_merge <id> <request>: a slice's merge_unresolved or
# merge_unconfirmed intent is abandoned: it moves to the slice's
# merge_history with the request and its outcome, and the slice is blocked
# merge_abandoned. Nothing is merged again without a retry.
resolve_merge() {
  _rs="$(jq -r .target "$2")"
  case "$(sf "$_rs" '"\(.status)/\(.blocker)"')" in
    blocked/merge_unresolved|blocked/merge_unconfirmed) ;;
    *) consume "$1" stale; return 0 ;;
  esac
  resolve_check ".slices[\"$_rs\"].merging" "$2"; _v="$RCV"
  if [ "$_v" = landed ]; then
    cp "$TMP/rpr.json" "$TMP/spr.json" || fail "cannot hold the PR record"
    landed "$_rs" "$(sf "$_rs" .merging.head)" "arb/$(sf "$_rs" '.launch.slug')"
    consume "$1" stale; return 0
  fi
  [ "$_v" = applied ] || { consume "$1" "$_v"; return 0; }
  st --arg s "$_rs" --arg i "$1" --arg n "$NOW" --slurpfile r "$2" '
    .merge_history = ((.merge_history // []) + [.slices[$s].merging + {generation: .generation, target: $s,
                       resolved_by: $i, outcome: $r[0].outcome, resolved_at: $n}])
    | .slices[$s] |= (.merging = null | .blocker = "merge_abandoned" | .changed_at = $n)
    | .consumed += [{id: $i, result: "applied"}]'
}
for _id in $(req_ids); do
  _f="$TMP/batch/requests/$_id.json"
  # Already settled this cycle (a stale generation, above).
  jq -e --arg i "$_id" 'any(.consumed[]; (if type == "object" then .id else . end) == $i)' "$TMP/st.json" >/dev/null && continue
  arb_strict_json "$_f" || { consume "$_id" invalid; continue; }
  _act="$(jq -r 'if type == "object" then (.action // "") | tostring else "" end' "$_f")"
  case "$_act" in
    # replan: the route step's; close_fence: applied in 2a'.
    replan|close_fence) continue ;;
    retry|resolve_merge) ;;
    *) consume "$_id" invalid; continue ;;
  esac
  # A slice (retry) or a target (resolve_merge: a slice, or plans).
  jq -e '(.generation | type) == "number" and .generation >= 1 and .generation == (.generation | floor)
         and ((if .action == "resolve_merge" then .target else .slice end) | type) == "string"' "$_f" >/dev/null 2>&1 ||
    { consume "$_id" invalid; continue; }
  _sl="$(jq -r 'if .action == "resolve_merge" then .target else .slice end' "$_f")"
  jq -e --argjson g "$GEN" '.generation == $g' "$_f" >/dev/null || { consume "$_id" stale; continue; }
  # The plans' resolve_merge applies only at their unresolved stop (2b).
  if [ "$_act" = resolve_merge ] && [ "$_sl" = plans ]; then consume "$_id" stale; continue; fi
  [ "$(sf "$_sl" 'type')" = object ] || { consume "$_id" invalid; continue; }
  if [ "$_act" = resolve_merge ]; then resolve_merge "$_id" "$_f"; continue; fi
  # A sent merge intent is reconciled before any request for its slice: the
  # request waits, unconsumed, until GitHub's record settles it.
  [ "$(sf "$_sl" '.merging.sent // false')" != true ] || continue
  _v="$(jq -r --slurpfile st "$TMP/st.json" '
    . as $r
    | if (.expect | type) != "object" or (.expect.attempt | type) != "number" or (.expect.status | type) != "string" then "invalid"
    elif ($st[0].slices[.slice] | .attempt != $r.expect.attempt or .status != $r.expect.status) then "stale"
    elif (.expect.status | IN("failed", "blocked", "ci_failed", "needs_sync") | not) then "invalid"
    else "apply" end' "$_f")" || fail "cannot read request $_id"
  if [ "$_v" != apply ]; then consume "$_id" "$_v"; continue; fi
  # Waits, unconsumed: an open fence (S11), or an unbound hold for the
  # launch's token (S10).
  jq -e --arg s "$_sl" 'any((.fences // [])[]; .open == true and .slice == $s)' "$TMP/st.json" >/dev/null && continue
  if [ -n "$(sf "$_sl" '.launch.token // ""')" ] && tok_held "$(sf "$_sl" .launch.token)" unbound; then continue; fi
  _back="$(jq -r --arg s "$_sl" 'if any(.slices[]; .id == $s and .contract == true) then "contract" else "pending" end' "$TMP/g.json")"
  # The outgoing attempt's PR and child, if any, are recorded in leftovers
  # first (R3): a replan in the same batch must still find them.
  st --arg i "$_id" --arg s "$_sl" --arg n "$NOW" --arg b "$_back" '
    .slices[$s] as $o
    | .leftovers = ((.leftovers // []) + (if ($o.pr // $o.observed_pr // null) != null or ($o.child // null) != null
                                               or (($o.open_prs // []) | length) > 0
        then [{generation: .generation, slice: $s, status: $o.status, attempt: $o.attempt, pr: ($o.pr // $o.observed_pr // null),
               child: ($o.child // null), open_prs: ($o.open_prs // []), reason: "retried", at: $n}] else [] end))
    | .slices[$s] |= (del(.open_prs) | .status = $b | .child = null | .pr = null | .observed_pr = null | .head = null | .outcome = null
                    | .blocker = null | .launch = null | .merging = null | .authorised_at = null | .review = null
                    | .checks = null | .checks_for = null | .changed_at = $n)
    | .consumed += [{id: $i, result: "applied"}]'
done

# A resumed launch that a request just moved on is not resumed.
if [ -n "$RESUME" ] && [ "$(sf "$RESUME" '.status')" != launching ]; then RESUME=""; fi

# withdraw <slice>: a launch refused for capacity goes (admission admitted
# nothing for it, so no fence, S5): its attempt and the prefix's high-water
# mark back to what they were before it.
withdraw() {
  st --arg s "$1" --arg n "$NOW" '
    (.slices[$s].launch // {}) as $l
    | (if ($l.prev_hw | type) == "number" then .attempts[.slices[$s].attempt_prefix] = $l.prev_hw else . end)
    | .slices[$s] |= (.status = "pending" | .attempt = .launch.prev_attempt
                      | .launch = null | .blocker = null | .changed_at = $n)'
}
# A replan for this generation in the batch (S7): everything above is
# reconciled. While anything is in flight (decided from state.json alone:
# trust.sh arb_epic_draining) merges still go on but nothing starts; once
# drained the cycle stops, and the next run's route step applies it.
REPLAN_DRAIN=""
if [ -n "$REPLAN" ]; then
  _rc=0; arb_epic_draining "$TMP/st.json" || _rc=$?
  [ "$_rc" -ne 2 ] || fail "state.json has a malformed merge intent"
  [ "$_rc" -eq 0 ] || out stuck replan_pending
  REPLAN_DRAIN=1
fi

# --- 3. one mutation ------------------------------------------------------------------
# In auto mode the dispatcher sends merges itself (owner_merge hints were
# dropped before 2b; this repeats it for the step's own reading): every owner_merge blocker
# from an earlier owner-mode cycle goes before any intent is saved, so the
# owner is never asked to merge a PR the dispatcher has taken over.
[ "$MERGES" = owner ] || st '.slices |= map_values(if .blocker == "owner_merge" then .blocker = null else . end)'
# The plans PR first, until merged.
if [ "$(jq -r '.plans.status' "$TMP/st.json")" != merged ]; then
  # A sent merge is never sent again (MERGES); reconciliation settles it.
  if jq -e '.plans.merging.sent == true' "$TMP/st.json" >/dev/null; then out wait merge_reconcile; fi
  checks "$TMP/ppr.json" "$PCOMMIT" "$(jq -r .plans.authorised_at "$TMP/st.json")"
  case "$CHK" in
    wait) out wait plans_checks ;;
    failed) st '.plans.status = "ci_failed"'; out stuck plans_ci_failed ;;
  esac
  # The receipt: the approval pins this commit, and its diff (a rename's
  # source included) stays inside the epic's slice directory.
  ghr "$TMP/pd.json" "repos/$REPO/compare/$TIP...$PCOMMIT" || unreachable "the plans diff"
  # The merge base must be the approval's own base, so the diff is the one
  # the plan check and the critic judged.
  jq -e --arg d "docs/slices/$EPIC/" --arg mb "$(jq -r .base_sha "$TMP/g.json")" '.merge_base_commit.sha == $mb
        and (.files | type) == "array" and (.files | length) < 300 and (.files | length) > 0
        and all(.files[]; (.filename | startswith($d)) and ((.previous_filename // $d) | startswith($d)))' "$TMP/pd.json" >/dev/null 2>&1 ||
    { st '.plans.status = "changed"'; save; out stuck plans_pr_changed; }
  # Checks accepted for the approved commit: a CI rerun's earlier ci_failed
  # no longer holds, whatever follows (a merge, behind, or the owner).
  st --argjson c "$CHK_IDS" --argjson n "$(jq -r .plans.number "$TMP/st.json")" --arg h "$PCOMMIT" \
    '.plans.checks = $c | .plans.checks_for = {pr: $n, head: $h} | .plans.status = "open"'
  if [ "$MERGES" != auto ]; then
    owner_ready plans "" "$(jq -r .plans.number "$TMP/st.json")" "$PCOMMIT" "$PBR"
    out wait plans_owner_merge
  fi
  if merge_pr plans "" "$(jq -r .plans.number "$TMP/st.json")" "$PCOMMIT" "$PBR"; then
    st --arg m "$MERGED" '.plans.status = "merged" | .plans.merge_commit = $m | .plans.merging = null | .plans.owner_merge = false'
    commit_settled plans
  fi
  out wait plans_merging
fi

# Otherwise one eligible approved slice.
for _s in $IDS; do
  [ "$(sf "$_s" '.status')" = approved ] || continue
  # A sent merge is never sent again (MERGES), and it does not hold up
  # other slices' merges or starts.
  [ "$(sf "$_s" '.merging.sent // false')" != true ] || continue
  _pr="$(sf "$_s" .pr)"; _h="$(sf "$_s" .head)"; _hb="arb/$(sf "$_s" '.launch.slug')"
  pr_view "$_pr" "$TMP/spr.json" || unreachable "slice $_s PR"
  # Landed since 2e read it open (the owner merged in between): adopted
  # before its checks or receipt are read.
  if jq -e '.merged_at != null' "$TMP/spr.json" >/dev/null; then landed "$_s" "$_h" "$_hb"; continue; fi
  checks "$TMP/spr.json" "$_h" "$(sf "$_s" .authorised_at)"
  case "$CHK" in
    # Checks pending again (a rerun): no longer ready for the owner.
    wait) st --arg s "$_s" '.slices[$s].blocker |= (if . == "owner_merge" then null else . end)'; continue ;;
    failed) set_slice "$_s" ci_failed checks; continue ;;
  esac
  receipt "$_s" && [ "$RHEAD" = "$_h" ] && [ "$RPR" = "$_pr" ] || { set_slice "$_s" blocked no_receipt; continue; }
  # Bound to the PR and head they were accepted for: the evidence pack counts
  # them only for that PR and head.
  st --arg s "$_s" --argjson c "$CHK_IDS" --argjson n "$_pr" --arg h "$_h" \
    '.slices[$s].checks = $c | .slices[$s].checks_for = {pr: $n, head: $h}'
  if [ "$MERGES" != auto ]; then
    owner_ready slice "$_s" "$_pr" "$_h" "$_hb" || continue
    st --arg s "$_s" '.slices[$s].blocker = "owner_merge"'; continue
  fi
  if merge_pr slice "$_s" "$_pr" "$_h" "$_hb"; then
    set_slice "$_s" merged "" "| .merge_commit = \"$MERGED\" | .merging = null | .owner_merge = false"
    commit_settled "$_s"
  fi
  out wait slice_merging
done

# plan_blob <path>: the bytes of <path> at the tip into $TMP/planbytes, only
# when the tree entry is a regular file (never a symlink or submodule). 1
# when it is not one.
plan_blob() {
  # Objects the tip references must be readable: a miss is a read error. Only
  # a tree that lacks the path (or holds no regular file there) is a changed
  # plan.
  ghr "$TMP/tc.json" "repos/$REPO/git/commits/$TIP" || unreachable "the tip commit"
  _tree="$(jq -r '.tree.sha // ""' "$TMP/tc.json")"
  isv "$_tree" "$SHA_ERE" || unreachable "the tip's tree"
  _rest="$1"
  while :; do
    _comp="${_rest%%/*}"
    ghr "$TMP/tt.json" "repos/$REPO/git/trees/$_tree" || unreachable "a tree of the tip"
    jq -e '.truncated == false and (.tree | type) == "array"' "$TMP/tt.json" >/dev/null 2>&1 || unreachable "a tree"
    if [ "$_comp" = "$_rest" ]; then
      _sha="$(jq -r --arg c "$_comp" '[.tree[] | select(.path == $c and .type == "blob" and (.mode == "100644" or .mode == "100755"))]
                | if length == 1 then .[0].sha else "" end' "$TMP/tt.json")"
      isv "$_sha" "$SHA_ERE" || return 1
      ghr "$TMP/blob.json" "repos/$REPO/git/blobs/$_sha" || unreachable "the plan blob"
      jq -e '.encoding == "base64" and (.content | type) == "string"' "$TMP/blob.json" >/dev/null 2>&1 || unreachable "a blob"
      jq -r .content "$TMP/blob.json" | tr -d '\n' | base64 -d > "$TMP/planbytes" 2>/dev/null || unreachable "a blob (encoding)"
      return 0
    fi
    _tree="$(jq -r --arg c "$_comp" '[.tree[] | select(.path == $c and .type == "tree")] | if length == 1 then .[0].sha else "" end' "$TMP/tt.json")"
    isv "$_tree" "$SHA_ERE" || return 1
    _rest="${_rest#*/}"
  done
}

# eligible <slice>: the start conditions, read now. 0 sets EL_ANC (the
# ancestors, comma-separated), EL_FILE, EL_PSHA and EL_TITLE; 1 with the slice
# set blocked (deps_not_on_branch or plan_changed), or 2 while a dependency
# is unmerged (nothing recorded).
# blk <slice> <blocker>: blocks a slice; a launching one (a resumed launch
# whose recheck failed, a reservation conflict) is fenced, since it leaves
# `launching` without a known child.
blk() { if [ "$(sf "$1" .status)" = launching ]; then fence_launch "$1" "$2"; else set_slice "$1" blocked "$2"; fi; }
eligible() {
  EL_ANC="$(jq -r .plans.merge_commit "$TMP/st.json")"
  # The dependency list, read whole: a list that cannot be read fails the
  # cycle (never an empty loop that would start the slice).
  _deps="$(jq -r --arg s "$1" '[.slices[] | select(.id == $s)] | if length == 1 and (.[0].depends_on | type) == "array"
            and all(.[0].depends_on[]; type == "string") then .[0].depends_on[] else error("bad") end' "$TMP/g.json")" ||
    fail "cannot read the dependencies of slice $1"
  for _d in $_deps; do
    [ "$(sf "$_d" '.status')" = merged ] || return 2
    EL_ANC="$EL_ANC,$(sf "$_d" .merge_commit)"
  done
  for _a in $(printf '%s' "$EL_ANC" | tr ',' ' '); do
    on_branch "$_a" || { blk "$1" deps_not_on_branch; return 1; }
  done
  EL_FILE="$(jq -r --arg s "$1" '.slices[] | select(.id == $s) | .file' "$TMP/g.json")"
  EL_PSHA="$(jq -r --arg s "$1" '.slices[] | select(.id == $s) | .plan_sha256' "$TMP/g.json")"
  plan_blob "$EL_FILE" || { blk "$1" plan_changed; return 1; }
  [ "$(sha256sum < "$TMP/planbytes" | cut -d' ' -f1)" = "$EL_PSHA" ] || { blk "$1" plan_changed; return 1; }
  # The title: the plan's first "# " heading, printable, at most 120 bytes;
  # the slice id when it has none.
  EL_TITLE="$(LC_ALL=C sed -n 's/^# //p' "$TMP/planbytes" | head -n 1 | LC_ALL=C tr -cd '[:print:]' | cut -c1-120)"
  [ -n "$EL_TITLE" ] || EL_TITLE="$1"
  return 0
}

# spawner_room: this epic instance may spawn another child. At 400 children
# (decision 0011) it starts nothing and is stuck spawner_full; the
# orchestrator ends it and starts a successor, which fences any launch it
# left and attaches the children it started (by slug and token).
# Admission binds a reservation by reading one page of 500 children, so the
# cap keeps every binding within that page.
spawner_room() {
  eng_kids "$SELF" "$TMP/self-kids.json"
  [ "$(jq length "$TMP/self-kids.json")" -lt 400 ] || out stuck spawner_full
}

# reserve_and_start <slice>: the slice's launch intent is committed with
# reserved false; its token is reserved and, when admitted, reserved turns
# true durably and the recorded start is returned. `already` counts only
# when the record shows both reservations of the token held for this
# instance and bound to no run (a bound one means a run exists: blocked).
# Refused for capacity: the intent is withdrawn and CAPACITY set.
reserve_and_start() {
  _tok="$(sf "$1" .launch.token)"
  # W1 must be durable before W2 (S5). A resumed launch may have been read
  # from a state.json whose rename an earlier cycle saw but never synced:
  # synced again here, under the state lock, or nothing is reserved.
  sync "$STATE" && sync "$ER" || fail "the launch record is not known durable; nothing reserved"
  # Nothing touches the shared admission record under maintenance (S2): the
  # check comes after the cycle's last read, right before admission.
  [ ! -e "$MAINT" ] || out wait maintenance
  _rc=0
  ARB_ADMISSION_LOCK_WAIT="${ARB_ADMISSION_LOCK_WAIT:-30}" sh "$HERE/arb-admission.sh" --reserve --workflow ARB-slice \
    --token "$_tok" --parent "$SELF" --with-review --limit "$MAXF" > "$TMP/adm.json" 2> "$TMP/adm.err" || _rc=$?
  case "$_rc" in
    0) ;;
    # A conflict with what the record holds for this token (held for another
    # parent, spent, partly released): the orchestrator decides; a retry
    # moves to the next attempt and token.
    2) cat "$TMP/adm.err" >&2
       grep -q 'is already used' "$TMP/adm.err" || fail "admission refused the reservation as bad input"
       fence_launch "$1" reservation_conflict; return 0 ;;
    *) cat "$TMP/adm.err" >&2; unreachable "the admission record" ;;
  esac
  # The response is exactly one strict JSON object, classified once, and
  # each class has its own branch. Only an explicit refusal (admitted and
  # already both false, with the count and limit it was refused at) withdraws
  # the intent; anything else (empty, several values, another shape) keeps
  # W1, whose token the next cycle reconciles (S5: an admitted attempt is
  # never reserved again under a new token).
  arb_strict_json "$TMP/adm.json" || unreachable "the admission response"
  _adm="$(jq -r 'if type != "object" then "bad"
      elif .admitted == true and .already == false then "admitted"
      elif .already == true and .admitted == false then "already"
      elif .admitted == false and .already == false and (.count | type) == "number" and (.limit | type) == "number" then "refused"
      else "bad" end' "$TMP/adm.json" 2>/dev/null)" || _adm=bad
  case "$_adm" in
    admitted|already) ;;
    refused) withdraw "$1"; CAPACITY=true; return 0 ;;
    *) unreachable "the admission response" ;;
  esac
  if [ "$_adm" = already ]; then
    cp "$TR/arb-admission.json" "$TMP/rec.json" 2>/dev/null && arb_strict_json "$TMP/rec.json" ||
      unreachable "the admission record"
    jq -e --arg t "$_tok" --arg p "$SELF" '[.reservations[] | select(.token == $t or .token == ($t + "/review"))]
          | length == 2 and all(.[]; .run == null)
          and any(.[]; .token == $t and .parent == $p)' "$TMP/rec.json" >/dev/null 2>&1 ||
      { fence_launch "$1" reservation_bound; return 0; }
  fi
  # Admitted (or already admitted to this launch): start it.
  # A launch saved by an earlier dispatcher carries the plan hash without
  # its path; the start check needs both, and the path is plan_path.
  st --arg s "$1" '.slices[$s].launch.reserved = true
    | .slices[$s].launch.inputs |= (if (.expect_plan_sha256 // "") != "" and .expect_plan_path == null
                                    then .expect_plan_path = .plan_path else . end)'
  save
  [ ! -e "$MAINT" ] || out wait maintenance
  jq -c --arg s "$1" '{slice: $s, inputs: .slices[$s].launch.inputs}' "$TMP/st.json" > "$TMP/start.json" ||
    fail "cannot build the start"
  out start "$1"
}

# Otherwise one start: first a launch this instance recorded but never
# reserved (its start conditions read again, and its branch still absent),
# then the first ready slice. Contract slices are never started here, and
# while one is unmerged nothing starts.
CAPACITY=false
# A fresh tip for the start: the plan bytes and ancestry checked are those of
# the branch now, not of the cycle's first read.
[ "$TIP_READS" -lt 8 ] || unreachable "the epic branch tip keeps moving"
TIP_READS=$((TIP_READS + 1)); read_tip
CONTRACT_OPEN="$(jq -r --slurpfile st "$TMP/st.json" '[.slices[] | select(.contract == true)
                   | select($st[0].slices[.id].status != "merged")] | length' "$TMP/g.json")"
if [ "$CONTRACT_OPEN" -eq 0 ] && [ -n "$RESUME" ]; then
  _rc=0; eligible "$RESUME" || _rc=$?
  if [ "$_rc" -eq 0 ]; then
    _rc=0; ghr "$TMP/br.json" "repos/$REPO/git/ref/heads/arb/$(sf "$RESUME" .launch.slug)" || _rc=$?
    if [ "$_rc" -eq 4 ]; then spawner_room; reserve_and_start "$RESUME"
    else fence_launch "$RESUME" branch_exists; fi
  elif [ "$_rc" -eq 2 ]; then
    fence_launch "$RESUME" deps_unmerged
  fi
fi
if [ "$CAPACITY" = false ] && [ "$CONTRACT_OPEN" -eq 0 ] && [ -z "$RESUME" ] && [ -z "$REPLAN_DRAIN" ]; then
  for _s in $IDS; do
    [ "$(sf "$_s" '.status')" = pending ] || continue
    # S11: a slice with an open fence (an earlier launch of it, in any
    # generation, not yet fenced by the procedure) is never launched.
    if jq -e --arg s "$_s" 'any((.fences // [])[]; .open == true and .slice == $s)' "$TMP/st.json" >/dev/null; then
      set_slice "$_s" blocked fence_open; continue
    fi
    _rc=0; eligible "$_s" || _rc=$?
    [ "$_rc" -eq 0 ] || continue
    # The next attempt: one past both the slice's attempt and its prefix's
    # high-water mark (an attempt number is never reused, W1). Its branch
    # must not exist (the design, before W1: pending -> blocked
    # branch_exists, for the owner); the attempt is used up, so a retry
    # moves to the one after it.
    _pre="$(sf "$_s" .attempt_prefix)"; _prev="$(sf "$_s" .attempt)"
    _hwm="$(jq -r --arg p "$_pre" '.attempts[$p] // 0' "$TMP/st.json")"
    _n=$(( (_prev > _hwm ? _prev : _hwm) + 1 ))
    [ "$_n" -le 99 ] || { set_slice "$_s" blocked attempts_exhausted; continue; }
    _rc=0; ghr "$TMP/br.json" "repos/$REPO/git/ref/heads/arb/$_pre$_n" || _rc=$?
    if [ "$_rc" -ne 4 ]; then
      st --arg s "$_s" --arg p "$_pre" --argjson k "$_n" '.slices[$s].attempt = $k
         | .attempts[$p] = ([(.attempts[$p] // 0), $k] | max)'
      set_slice "$_s" blocked branch_exists; continue
    fi
    # The launch token is unique per launch across every epic (the design,
    # W1): never derived from the epic or slice names.
    _slug="$_pre$_n"; _u="$(arb_new_uuid)" || fail "cannot make a launch token"; _tok="arb:$_u"
    spawner_room
    jq -n --arg s "$_s" --arg slug "$_slug" --arg f "$EL_FILE" --arg d "docs/slices/$EPIC" --arg t "$EPIC: $EL_TITLE" \
      --arg e "$EPIC" --arg run "$INIT_RUN" --arg tok "$_tok" --arg psha "$EL_PSHA" --arg anc "$EL_ANC" '
      {slug: $slug, plan_path: $f, plans_dir_path: $d, branch_families: "none",
       pr_title: $t, pr_body: "Slice \($s) of epic \($e), dispatched by ARB-epic run \($run).",
       arb_launch: $tok, expect_plan_sha256: $psha, expect_plan_path: $f, expect_ancestors: $anc, expect_fresh: "true"}' \
      > "$TMP/inputs.json" || fail "cannot build the start"
    # prev_hw is the prefix's high-water mark read from the state's own
    # attempts, before it is raised (withdraw restores it). The launch's time
    # is read now, as W1 is written, not at cycle entry: the 30-minute stall
    # (decision 0026) runs from the launch, whatever reconciliation took.
    _wn="$(date -u +%Y-%m-%dT%H:%M:%SZ)" && printf '%s' "$_wn" | grep -qxE '[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z' ||
      fail "cannot read the clock"
    st --arg s "$_s" --slurpfile i "$TMP/inputs.json" --arg sp "$SELF" --arg n "$_wn" --arg p "$_pre" \
       --argjson k "$_n" --argjson pv "$_prev" '
      (.attempts[$p] // 0) as $hw
      | .slices[$s] |= (.status = "launching" | .attempt = $k | .blocker = null | .changed_at = $n
                      | .checks = null | .checks_for = null
                      | .launch = {slug: $i[0].slug, token: $i[0].arb_launch, spawner: $sp, at: $n,
                                   reserved: false, prev_attempt: $pv, prev_hw: $hw, inputs: $i[0]})
      | .attempts[$p] = ([$hw, $k] | max)'
    save
    reserve_and_start "$_s"
    break
  done
fi

# --- 4. the result (out commits it) -------------------------------------------------------
# A waiting replan: the merges above may have drained the generation (the
# owner merged its last slice between two reads); then the cycle stops for
# it, whatever else the slices show.
if [ -n "$REPLAN" ]; then
  _rc=0; arb_epic_draining "$TMP/st.json" || _rc=$?
  [ "$_rc" -ne 2 ] || fail "state.json has a malformed merge intent"
  [ "$_rc" -eq 0 ] || out stuck replan_pending
fi
jq -e 'all(.slices[]; .status == "merged")' "$TMP/st.json" >/dev/null && out "done" all_merged
jq -e 'any(.slices[]; .status | IN("launching", "running", "approved"))' "$TMP/st.json" >/dev/null && out wait in_flight
[ "$CAPACITY" = false ] || out wait capacity
[ "$CONTRACT_OPEN" -eq 0 ] || out stuck contract_pending
out stuck no_progress
