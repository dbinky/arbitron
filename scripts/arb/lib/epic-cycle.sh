# shellcheck shell=sh
# shellcheck disable=SC2153,SC2016 # INIT_*, TR, EPIC, MAXF, HERE come from epic-dispatch.sh; jq programs are single-quoted
# epic-cycle.sh: ONE dispatcher cycle, sourced by epic-dispatch.sh --cycle
# (never run on its own). docs/designs/2026-12-03-arb-epic.md, "Dispatcher"
# and "Merge rule".
#
#   epic-dispatch.sh --cycle --init-key <key> --epic <slug> --max-in-flight <3-6>
#
# stdout, one JSON object:
#   {action: start | wait | done | stuck, reason, slices: {<id>: {status,
#    attempt, blocker}}, start: {slice, inputs} (only with start)}
# start.inputs are the ARB-slice inputs only the dispatcher knows (slug,
# plan_path, plans_dir_path, pr_title, pr_body, arb_launch, expect_*); the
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
#    nothing but the error count: wait, and after 6 such cycles in a row,
#    stuck unreachable.
# 3. At most one mutation: the plans PR's merge, else one eligible approved
#    slice's merge, else one start. Each external action is preceded by a
#    committed intent (merging, launching) and a maintenance check.
# 4. The result: done (every slice merged), start, wait, or stuck.
#
# TRUSTED: the arguments, the init output (repo_url, epic branch = target,
# run_id, workspace), records under the trusted root (state, approvals,
# requests, gate evidence, the admission record), the engine's own rows and
# variables (read through the trusted loopback API; script-node outputs and
# inputs, never model text), and GitHub's API. The spawning instance is this
# instance's own id: the last element of init.workspace, under
# workspaces/instances/, a UUID.

# --- output and failure helpers -----------------------------------------------------
# out <action> <reason>: prints the result from the working state and exits 0.
out() {
  jq -c --arg a "$1" --arg r "$2" --slurpfile st "$TMP/st.json" --slurpfile s "$TMP/start.json" '
    {action: $a, reason: $r,
     slices: ($st[0].slices | with_entries(.value |= {status, attempt, blocker: (.blocker // null)}))}
    + (if $a == "start" then {start: $s[0]} else {} end)' -n || fail "cannot print the result"
  exit 0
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
trap 'rm -rf "$TMP"; [ -z "$STAGE" ] || rm -f "$STAGE"' EXIT
trap 'exit 1' HUP INT TERM
echo '{}' > "$TMP/start.json"

[ -d "$ER" ] && [ ! -L "$ER" ] || { printf '{"slices":{}}' > "$TMP/st.json"; out stuck no_approval; }
command exec 7>>"$ER/state.lock" || fail "cannot open the state lock"
flock -w "${ARB_STATE_LOCK_WAIT:-30}" 7 || out_bare stuck epic_busy
[ ! -e "$MAINT" ] || out_bare wait maintenance

# --- state -------------------------------------------------------------------------
STATE="$ER/state.json"
[ -f "$STATE" ] && [ ! -L "$STATE" ] || { printf '{"slices":{}}' > "$TMP/st.json"; out stuck no_approval; }
cp "$STATE" "$TMP/st.json" || fail "cannot read state.json"
arb_strict_json "$TMP/st.json" || fail "state.json is malformed; it is never replaced blind"
jq -e '(type == "object") and (.generation | type) == "number" and (.approval | type) == "string"
       and .approval == "plans/g\(.generation).json" and (.slices | type) == "object"
       and (.consumed | type) == "array" and ((.unreachable // 0) | type) == "number"' "$TMP/st.json" >/dev/null 2>&1 ||
  { jq -e '.approval == null' "$TMP/st.json" >/dev/null 2>&1 && out stuck no_approval; fail "state.json is malformed; it is never replaced blind"; }
GEN="$(jq -r .generation "$TMP/st.json")"
cp "$ER/plans/g$GEN.json" "$TMP/g.json" 2>/dev/null || fail "the approval plans/g$GEN.json is missing"
arb_strict_json "$TMP/g.json" || fail "the approval plans/g$GEN.json is malformed"
jq -e --argjson g "$GEN" --arg e "$EPIC" --arg b "$EBR" '.generation == $g and .epic == $e and .epic_branch == $b
       and (.commit | type == "string" and test("\\A[0-9a-f]{40}\\z")) and (.slices | type) == "array"' "$TMP/g.json" >/dev/null 2>&1 ||
  fail "the approval plans/g$GEN.json does not belong to this epic and branch"
PCOMMIT="$(jq -r .commit "$TMP/g.json")"
cp "$TMP/st.json" "$TMP/st0.json"

# st <jq args...>: one change to the working state.
st() { jq "$@" "$TMP/st.json" > "$TMP/st.new" && mv "$TMP/st.new" "$TMP/st.json" || fail "cannot update the state"; }
NOW="$(date -u +%Y-%m-%dT%H:%M:%SZ)" && printf '%s' "$NOW" | grep -qxE '[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z' ||
  fail "cannot read the clock"
NOWS="$(date -u +%s)" || fail "cannot read the clock"

# save: replaces state.json atomically and durably with the working state
# (a no-op when unchanged), after a maintenance check.
save() {
  cmp -s "$TMP/st.json" "$TMP/st0.json" && return 0
  [ ! -e "$MAINT" ] || out wait maintenance
  STAGE="$(mktemp "$ER/.state.XXXXXX")" || fail "cannot write state.json"
  cp "$TMP/st.json" "$STAGE" && sync "$STAGE" || fail "cannot write state.json durably"
  mv -f "$STAGE" "$STATE" || fail "cannot write state.json"
  STAGE=""
  sync "$ER" || fail "state.json was replaced but is not known durable"
  cp "$TMP/st.json" "$TMP/st0.json"
}

# unreachable <what>: a transient read error. Nothing else this cycle is kept;
# the count moves on (and resets on the next clean cycle).
unreachable() {
  echo "epic-dispatch: read error: $1" >&2
  cp "$TMP/st0.json" "$TMP/st.json"
  st '.unreachable = ((.unreachable // 0) + 1)'
  save
  [ "$(jq -r .unreachable "$TMP/st.json")" -lt 6 ] || out stuck unreachable
  out wait unreachable
}

# --- reads ---------------------------------------------------------------------------
# eng <path> <out>: an engine read; 0 ok, 4 not found, else unreachable.
# (Every status is captured with `|| _rc=$?`: the caller runs under set -e.)
eng() { _rc=0; arb_api_get "$1" "$2" || _rc=$?; [ "$_rc" -eq 0 ] || [ "$_rc" -eq 4 ] || unreachable "engine $1"; return "$_rc"; }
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
UUID_ERE='[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}'
SHA_ERE='[0-9a-f]{40}'
isv() { printf '%s' "$1" | grep -qxE "$2"; }

# The epic branch tip, read once: every ancestry and plan check this cycle
# uses this one commit.
ghr "$TMP/tip.json" "repos/$REPO/git/ref/heads/$EBR" || fail "the epic branch $EBR does not exist"
TIP="$(jq -r 'if .object.type == "commit" then .object.sha else "" end' "$TMP/tip.json")"
isv "$TIP" "$SHA_ERE" || unreachable "the epic branch tip"

# on_branch <sha>: 0 when <sha> is an ancestor of (or equal to) the tip.
on_branch() {
  ghr "$TMP/cmp.json" "repos/$REPO/compare/$1...$TIP" || return 1
  jq -e '.status == "ahead" or .status == "identical"' "$TMP/cmp.json" >/dev/null
}

# pr_view <n> <out>: the PR's own record (pulls API), or 4.
pr_view() {
  _rc=0; ghr "$2" "repos/$REPO/pulls/$1" || _rc=$?
  [ "$_rc" -eq 0 ] || return "$_rc"
  jq -e '(.number | type) == "number" and (.head.sha | type) == "string" and (.base.ref | type) == "string"
         and (.head.ref | type) == "string" and (.state | type) == "string"' "$2" >/dev/null 2>&1 ||
    unreachable "pull $1 (unexpected shape)"
}

# --- 2a. requests ------------------------------------------------------------------
# requests/<id>.json, written by the orchestrator: {action: retry, slice,
# expect: {attempt, status}} or {action: adopt, slice, child, expect}. An id
# already in consumed is never applied again; a request whose expect no longer
# matches is consumed as stale; replan is left for the run's route step.
if [ -d "$ER/requests" ]; then
  for _f in "$ER/requests"/*.json; do
    [ -f "$_f" ] && [ ! -L "$_f" ] || continue
    _id="${_f##*/}"; _id="${_id%.json}"
    isv "$_id" '[a-z0-9][a-z0-9-]{0,63}' || continue
    jq -e --arg i "$_id" 'any(.consumed[]; (.id // .) == $i)' "$TMP/st.json" >/dev/null && continue
    cp "$_f" "$TMP/req.json" 2>/dev/null && arb_strict_json "$TMP/req.json" || { st --arg i "$_id" '.consumed += [{id: $i, result: "invalid"}]'; continue; }
    _act="$(jq -r 'if type == "object" then (.action // "") else "" end' "$TMP/req.json")"
    case "$_act" in
      replan) continue ;;
      retry|adopt) ;;
      *) st --arg i "$_id" '.consumed += [{id: $i, result: "invalid"}]'; continue ;;
    esac
    _v="$(jq -r --slurpfile st "$TMP/st.json" '
      . as $r
      | if (.slice | type) != "string" or ($st[0].slices[.slice] == null) then "invalid"
      elif (.expect | type) != "object" or (.expect.attempt | type) != "number" or (.expect.status | type) != "string" then "invalid"
      elif .action == "adopt" and ((.child | type) != "string" or (.child | test("\\A[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\\z") | not)) then "invalid"
      elif ($st[0].slices[.slice] | .attempt != $r.expect.attempt or .status != $r.expect.status) then "stale"
      elif .action == "retry" and (.expect.status | IN("failed", "blocked", "ci_failed", "needs_sync", "launching") | not) then "invalid"
      elif .action == "adopt" and (.expect.status | IN("failed", "launching") | not) then "invalid"
      else "apply" end' "$TMP/req.json")" || fail "cannot read request $_id"
    if [ "$_v" != apply ]; then st --arg i "$_id" --arg r "$_v" '.consumed += [{id: $i, result: $r}]'; continue; fi
    _sl="$(jq -r .slice "$TMP/req.json")"
    if [ "$_act" = retry ]; then
      st --arg i "$_id" --arg s "$_sl" --arg n "$NOW" '
        .slices[$s] |= (.status = "pending" | .child = null | .pr = null | .head = null | .outcome = null
                        | .blocker = null | .launch = null | .merging = null | .authorised_at = null | .review = null
                        | .changed_at = $n)
        | .consumed += [{id: $i, result: "applied"}]'
    else
      st --arg i "$_id" --arg s "$_sl" --arg c "$(jq -r .child "$TMP/req.json")" --arg n "$NOW" '
        .slices[$s] |= (.status = "running" | .child = $c | .outcome = null | .blocker = null | .changed_at = $n)
        | .consumed += [{id: $i, result: "applied"}]'
    fi
  done
fi

# --- 2b. the plans PR -------------------------------------------------------------
PBR="arb/$EPIC-plans-g$GEN"
# Earlier generations' plans PRs are closed, retried every cycle until GitHub
# shows each closed or merged (it follows from the committed generation).
_k=1
while [ "$_k" -lt "$GEN" ]; do
  ghr "$TMP/old.json" "repos/$REPO/pulls?head=${REPO%%/*}:arb/$EPIC-plans-g$_k&state=open&per_page=100" ||
    unreachable "generation $_k plans PRs"
  for _o in $(jq -r --arg b "arb/$EPIC-plans-g$_k" '.[] | select(.head.ref == $b and .state == "open") | .number' "$TMP/old.json"); do
    isv "$_o" '[1-9][0-9]{0,8}' || continue
    [ ! -e "$MAINT" ] || out wait maintenance
    (cd "$TMP" && gh api -X PATCH "repos/$REPO/pulls/$_o" -f state=closed) >/dev/null 2>&1 ||
      echo "epic-dispatch: could not close the generation $_k plans PR #$_o; retried next cycle" >&2
  done
  _k=$((_k + 1))
done
# set_slice <id> <status> <blocker or ""> [extra jq assignments]
set_slice() {
  st --arg s "$1" --arg t "$2" --arg b "$3" --arg n "$NOW" \
    ".slices[\$s] |= (.status = \$t | .blocker = (if \$b == \"\" then null else \$b end) | .changed_at = \$n ${4:-})"
}

if [ "$(jq -r '.plans.status // ""' "$TMP/st.json")" != merged ]; then
  ghr "$TMP/plist.json" "repos/$REPO/pulls?head=${REPO%%/*}:$PBR&state=all&per_page=100" || unreachable "the plans PR list"
  jq -e 'type == "array" and length < 100' "$TMP/plist.json" >/dev/null || unreachable "the plans PR list (shape)"
  _n="$(jq -r --arg b "$PBR" '[.[] | select(.head.ref == $b)] | if length == 1 then .[0].number else "" end' "$TMP/plist.json")"
  _cnt="$(jq -r --arg b "$PBR" '[.[] | select(.head.ref == $b)] | length' "$TMP/plist.json")"
  if [ "$_cnt" -gt 1 ]; then st '.plans.status = "changed"'; save; out stuck plans_pr_changed; fi
  if [ -z "$_n" ]; then
    # Not published yet: the publish stage comes first.
    save; out stuck plans_pr_missing
  fi
  pr_view "$_n" "$TMP/ppr.json" || unreachable "the plans PR"
  if jq -e --arg b "$EBR" --arg c "$PCOMMIT" --arg r "$REPO" '.base.ref == $b and .head.sha == $c
        and .head.repo.full_name == $r and (.merged_at != null or .state == "open")' "$TMP/ppr.json" >/dev/null; then
    st --argjson n "$_n" --arg c "$PCOMMIT" --arg now "$NOW" \
      '.plans = ((.plans // {}) | .number = $n | .head = $c | .authorised_at = (.authorised_at // $now) | .status = (.status // "open"))'
  else
    st '.plans.status = "changed"'; save; out stuck plans_pr_changed
  fi
  if jq -e '.merged_at != null' "$TMP/ppr.json" >/dev/null; then
    _mc="$(jq -r '.merge_commit_sha // ""' "$TMP/ppr.json")"
    isv "$_mc" "$SHA_ERE" || unreachable "the plans PR merge commit"
    if on_branch "$_mc"; then
      _own="$(jq -r '.plans.merging // "" | tostring' "$TMP/st.json")"
      st --arg m "$_mc" --argjson o "$([ "$_own" = "" ] && echo true || echo false)" \
        '.plans.status = "merged" | .plans.merge_commit = $m | .plans.merging = null | .plans.owner_merge = $o'
    else
      st '.plans.status = "changed"'; save; out stuck plans_pr_changed
    fi
  fi
fi

# --- 2c/2d. slices ------------------------------------------------------------------
# slice_field <id> <jq expr>
sf() { jq -r --arg s "$1" ".slices[\$s] | $2" "$TMP/st.json"; }
IDS="$(jq -r '.slices[].id' "$TMP/g.json")"
RELAUNCH=""
for _s in $IDS; do
  _status="$(sf "$_s" '.status // ""')"
  case "$_status" in
    launching)
      _slug="$(sf "$_s" '.launch.slug // ""')"; _sp="$(sf "$_s" '.launch.spawner // ""')"
      isv "$_sp" "$UUID_ERE" || fail "slice $_s: launching with no recorded spawning instance"
      eng "/instances?parent=$_sp&limit=500&includeDismissed=true" "$TMP/kids.json" || unreachable "children of $_sp"
      jq -e --arg p "$_sp" 'type == "array" and length < 500 and ([.[].id] | length == (unique | length))
            and all(.[]; type == "object" and (.id | type) == "string" and (.workflowName | type) == "string"
                         and .parentInstanceId == $p)' "$TMP/kids.json" >/dev/null 2>&1 || unreachable "children of $_sp"
      _found=""; _nf=0
      for _c in $(jq -r '.[] | select(.workflowName == "ARB-slice") | .id' "$TMP/kids.json"); do
        isv "$_c" "$UUID_ERE" || unreachable "a child id"
        eng "/instances/$_c/variables" "$TMP/kv.json" || unreachable "child $_c variables"
        _ks="$(jq -r 'if type == "object" and (.slug | type) == "string" then .slug else "" end' "$TMP/kv.json")"
        if [ "$_ks" = "$_slug" ]; then _found="$_c"; _nf=$((_nf + 1)); fi
      done
      if [ "$_nf" -eq 0 ] && [ "$_sp" = "$SELF" ] && [ -z "$RELAUNCH" ]; then
        # This instance recorded the intent and has no such child: the start
        # was never acted on (stopped by maintenance, or the spawn failed).
        # Its recorded start goes out again; a spawner other than this
        # instance needs an orchestrator request instead.
        RELAUNCH="$_s"
      elif [ "$_nf" -eq 1 ]; then
        set_slice "$_s" running "" "| .child = \"$_found\""
      elif [ "$_nf" -gt 1 ]; then
        set_slice "$_s" blocked ambiguous_child
      fi ;;
  esac
  _status="$(sf "$_s" '.status // ""')"
  if [ "$_status" = running ]; then
    _c="$(sf "$_s" '.child // ""')"
    isv "$_c" "$UUID_ERE" || fail "slice $_s: running with no child id"
    eng "/instances/$_c" "$TMP/ci.json" || { set_slice "$_s" blocked child_missing; continue; }
    eng "/instances/$_c/variables" "$TMP/cv.json" || { set_slice "$_s" blocked child_missing; continue; }
    jq -e --arg c "$_c" 'type == "object" and .id == $c and .workflowName == "ARB-slice"
          and (.state | IN("queued", "running", "waiting", "paused", "completed", "failed", "cancelled"))' "$TMP/ci.json" >/dev/null 2>&1 ||
      unreachable "child $_c (unexpected row)"
    jq -e --arg s "$(sf "$_s" '.launch.slug // .slug // ""')" 'type == "object" and .slug == $s' "$TMP/cv.json" >/dev/null 2>&1 ||
      { set_slice "$_s" blocked child_mismatch; continue; }
    _st="$(jq -r .state "$TMP/ci.json")"
    _oc="$(jq -r 'if (.outcome | type) == "string" then .outcome else "" end' "$TMP/cv.json")"
    case "$_st:$_oc" in
      completed:approved)
        _rv="$(jq -r 'if (.review.childInstanceId | type) == "string" then .review.childInstanceId else "" end' "$TMP/cv.json")"
        isv "$_rv" "$UUID_ERE" || { set_slice "$_s" failed no_review "| .outcome = \"approved\""; continue; }
        set_slice "$_s" approved "" "| .outcome = \"approved\" | .review = \"$_rv\"" ;;
      *:halted|*:plan_halted) set_slice "$_s" halted "$_oc" "| .outcome = \"$_oc\"" ;;
      queued:*|running:*|waiting:*|paused:*) ;;
      cancelled:*) set_slice "$_s" failed cancelled "| .outcome = \"cancelled\"" ;;
      failed:|failed:running) set_slice "$_s" failed engine_failed "| .outcome = \"engine_failed\"" ;;
      *) isv "$_oc" '[a-z_]{1,40}' || _oc=unknown_outcome
         set_slice "$_s" failed "$_oc" "| .outcome = \"$_oc\"" ;;
    esac
  fi
done

# --- the merge rule ------------------------------------------------------------------
# checks <pr json> <head> <authorised_at>: sets CHK (eligible | wait | failed)
# and CHK_IDS (the accepted check-run ids, JSON). Every required check is
# taken from the latest attempt of its own workflow run, by the github-actions
# app: test and font-portability from layout.yml on pull_request for this
# head and branch; redaction from books.yml on pull_request_target, bound by
# exactly one arb-redaction notice naming this PR and head. A skipped test
# counts only when the trusted docs-paths.sh classifies the diff docs-only.
checks() {
  _pr="$(jq -r .number "$1")"; _hb="$(jq -r .head.ref "$1")"; _h="$2"; _since="$3"
  ghr "$TMP/cr.json" "repos/$REPO/commits/$_h/check-runs?per_page=100&filter=latest" || unreachable "check runs"
  jq -e '(.check_runs | type) == "array" and (.check_runs | length) < 100' "$TMP/cr.json" >/dev/null 2>&1 || unreachable "check runs (shape)"
  CHK=eligible; CHK_IDS='{}'
  for _name in test font-portability redaction; do
    _id="$(jq -r --arg n "$_name" '[.check_runs[] | select(.name == $n and .app.slug == "github-actions")]
             | if length == 1 then (.[0].id | tostring) elif length == 0 then "" else "many" end' "$TMP/cr.json")"
    case "$_id" in
      '') CHK=pending; continue ;;
      many) CHK=failed; echo "epic-dispatch: $_name: more than one latest check run" >&2; continue ;;
    esac
    jq -c --arg n "$_name" '.check_runs[] | select(.name == $n and .app.slug == "github-actions")' "$TMP/cr.json" > "$TMP/run1.json"
    _suite="$(jq -r '.check_suite.id' "$TMP/run1.json")"
    ghr "$TMP/wr.json" "repos/$REPO/actions/runs?check_suite_id=$_suite&per_page=10" || unreachable "workflow run of $_name"
    jq -e '(.workflow_runs | length) == 1' "$TMP/wr.json" >/dev/null 2>&1 || { CHK=pending; continue; }
    jq -c '.workflow_runs[0]' "$TMP/wr.json" > "$TMP/wr1.json"
    if [ "$_name" = redaction ]; then _want='.path == ".github/workflows/books.yml" and .event == "pull_request_target"'
    else _want='.path == ".github/workflows/layout.yml" and .event == "pull_request" and .head_sha == $h and .head_branch == $b'; fi
    jq -e --arg h "$_h" --arg b "$_hb" "$_want" "$TMP/wr1.json" >/dev/null 2>&1 ||
      { CHK=failed; echo "epic-dispatch: $_name: not from the expected workflow and event" >&2; continue; }
    _rid="$(jq -r .id "$TMP/wr1.json")"; _att="$(jq -r .run_attempt "$TMP/wr1.json")"
    ghr "$TMP/jobs.json" "repos/$REPO/actions/runs/$_rid/attempts/$_att/jobs?per_page=100" || unreachable "jobs of $_name"
    jq -e --arg n "$_name" --arg i "$_id" '[.jobs[] | select(.name == $n)] | length == 1 and (.[0].check_run_url | endswith("/" + $i))' \
      "$TMP/jobs.json" >/dev/null 2>&1 || { CHK=pending; continue; }
    _con="$(jq -r 'if .status == "completed" then (.conclusion // "") else "pending" end' "$TMP/run1.json")"
    case "$_con" in
      success) ;;
      skipped)
        if [ "$_name" != test ] || ! docs_only "$_pr" "$_h"; then CHK=failed; continue; fi ;;
      pending) CHK=pending; continue ;;
      *) CHK=failed; continue ;;
    esac
    if [ "$_name" = redaction ]; then
      ghr "$TMP/ann.json" "repos/$REPO/check-runs/$_id/annotations?per_page=100" || unreachable "redaction annotations"
      jq -e --arg m "pr=$_pr head=$_h" '[.[] | select(.title == "arb-redaction")]
            | length == 1 and .[0].annotation_level == "notice" and .[0].message == $m' "$TMP/ann.json" >/dev/null 2>&1 ||
        { CHK=failed; echo "epic-dispatch: redaction: no single arb-redaction notice for this PR and head" >&2; continue; }
    fi
    CHK_IDS="$(printf '%s' "$CHK_IDS" | jq -c --arg n "$_name" --arg i "$_id" '.[$n] = ($i | tonumber)')"
  done
  if [ "$CHK" = pending ]; then
    _t="$(jq -rn --arg t "$_since" '$t | fromdateiso8601')" || fail "a malformed authorised time"
    if [ $((NOWS - _t)) -ge 5400 ]; then CHK="failed"; else CHK="wait"; fi
  fi
}

# docs_only <pr> <head>: the trusted docs-paths.sh, run in the epic's trusted
# repo on the PR head and the tip, says "only".
docs_only() {
  [ -x "$TR/bin/docs-paths.sh" ] || return 1
  _er() { GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null GIT_TERMINAL_PROMPT=0 git -C "$ER/repo" \
            -c core.hooksPath=/dev/null -c protocol.allow=never -c protocol.https.allow=always "$@"; }
  _er fetch -q --no-tags --no-auto-maintenance "$INIT_REPO" "+refs/pull/$1/head:refs/arb/check/head" \
    "+refs/heads/$EBR:refs/arb/check/base" >/dev/null 2>&1 || unreachable "fetching PR $1 for the docs-only check"
  [ "$(_er rev-parse refs/arb/check/head)" = "$2" ] || return 1
  [ "$(cd "$ER/repo" && GIT_DIR=. GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null "$TR/bin/docs-paths.sh" \
        refs/arb/check/base refs/arb/check/head 2>/dev/null)" = only ]
}

# receipt <slice>: 0 when the slice's final ARB-review recorded one SHA for
# finalize, the last gates and plan-keep, its gate summary under the trusted
# root passes for that SHA, and a required judge ruled pass with a family
# other than the doers'. Sets RHEAD, RPR.
receipt() {
  _c="$(sf "$1" .child)"; _r="$(sf "$1" .review)"
  eng "/instances?parent=$_c&limit=500&includeDismissed=true" "$TMP/rk.json" || return 1
  jq -e --arg r "$_r" --arg p "$_c" 'type == "array" and length < 500
        and any(.[]; .id == $r and .workflowName == "ARB-review" and .parentInstanceId == $p)' "$TMP/rk.json" >/dev/null 2>&1 || return 1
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
    _fs="$(sha256sum < "$_ev/tamper/findings.json" | cut -d' ' -f1)" || return 1
    jq -e --arg h "$RHEAD" --arg fs "$_fs" '
      def fam: (. // "") | tostring | ascii_downcase | gsub("^\\s+|\\s+$"; "");
      .sha == $h and .verdict == "pass" and .findings_sha256 == $fs
      and (.doer_family | fam) != "" and (.judge_family | fam) != "" and (.doer_family | fam) != (.judge_family | fam)' \
      "$_ev/judge.json" >/dev/null 2>&1 || return 1
  fi
  return 0
}

# merge_pr <kind: plans|slice> <slice or ""> <pr> <head>: the merge through
# the API with sha pinned, after a committed merging intent and a final
# maintenance check. Sets MERGED (the merge commit) or the slice's status.
merge_pr() {
  if [ "$1" = plans ]; then st --arg h "$4" --arg n "$NOW" '.plans.merging = {at: $n, head: $h}'
  else st --arg s "$2" --arg h "$4" --arg n "$NOW" '.slices[$s].merging = {at: $n, head: $h}'; fi
  save
  [ ! -e "$MAINT" ] || out wait maintenance
  if (cd "$TMP" && gh api -X PUT "repos/$REPO/pulls/$3/merge" -f sha="$4" -f merge_method=merge) > "$TMP/m.json" 2> "$TMP/m.err" &&
     jq -e '.merged == true and (.sha | type) == "string"' "$TMP/m.json" >/dev/null 2>&1; then
    MERGED="$(jq -r .sha "$TMP/m.json")"
    return 0
  fi
  MERGED=""
  # Refused or lost: GitHub's own record of the PR decides, next cycle or now.
  pr_view "$3" "$TMP/after.json" || unreachable "PR $3 after a merge attempt"
  if jq -e '.merged_at != null' "$TMP/after.json" >/dev/null; then return 1; fi
  if jq -e '.mergeable_state == "behind"' "$TMP/after.json" >/dev/null; then
    if [ "$1" = plans ]; then st '.plans.merging = null'; save; out stuck plans_needs_sync; fi
    set_slice "$2" needs_sync behind "| .merging = null"; save; return 1
  fi
  if grep -q 'HTTP 409' "$TMP/m.err"; then
    if [ "$1" = plans ]; then st '.plans.status = "changed" | .plans.merging = null'; save; out stuck plans_pr_changed; fi
    set_slice "$2" blocked pr_changed "| .merging = null"; save; return 1
  fi
  unreachable "the merge of PR $3"
}

# --- 2d. approved slices whose PR GitHub shows merged; their authorisation ---------
for _s in $IDS; do
  [ "$(sf "$_s" '.status')" = approved ] || continue
  if [ "$(sf "$_s" '.head // ""')" = "" ]; then
    if receipt "$_s"; then
      set_slice "$_s" approved "" "| .head = \"$RHEAD\" | .pr = $RPR | .authorised_at = \"$NOW\""
    else
      set_slice "$_s" blocked no_receipt; continue
    fi
  fi
  _pr="$(sf "$_s" .pr)"; _h="$(sf "$_s" .head)"
  pr_view "$_pr" "$TMP/spr.json" || { set_slice "$_s" blocked pr_changed; continue; }
  _slug="$(sf "$_s" '.launch.slug')"
  if jq -e '.merged_at != null' "$TMP/spr.json" >/dev/null; then
    _mc="$(jq -r '.merge_commit_sha // ""' "$TMP/spr.json")"
    if [ "$(jq -r .head.sha "$TMP/spr.json")" = "$_h" ] && isv "$_mc" "$SHA_ERE" && on_branch "$_mc"; then
      _own=true; [ "$(sf "$_s" '.merging // "" | tostring')" = "" ] || _own=false
      set_slice "$_s" merged "" "| .merge_commit = \"$_mc\" | .merging = null | .owner_merge = $_own"
    else
      set_slice "$_s" blocked foreign_merge
    fi
    continue
  fi
  jq -e --arg b "$EBR" --arg h "$_h" --arg r "$REPO" --arg hb "arb/$_slug" '.state == "open" and .base.ref == $b
        and .head.sha == $h and .head.repo.full_name == $r and .head.ref == $hb' "$TMP/spr.json" >/dev/null ||
    set_slice "$_s" blocked pr_changed
done
st '.unreachable = 0'
save

# --- 3. one mutation ------------------------------------------------------------------
# The plans PR first, until merged.
if [ "$(jq -r '.plans.status' "$TMP/st.json")" != merged ]; then
  checks "$TMP/ppr.json" "$PCOMMIT" "$(jq -r .plans.authorised_at "$TMP/st.json")"
  case "$CHK" in
    wait) out wait plans_checks ;;
    failed) st '.plans.status = "ci_failed"'; save; out stuck plans_ci_failed ;;
  esac
  # The receipt: the approval pins this commit, and the diff is plans only.
  ghr "$TMP/pd.json" "repos/$REPO/compare/$TIP...$PCOMMIT" || unreachable "the plans diff"
  jq -e --arg d "docs/slices/$EPIC/" '(.files | type) == "array" and (.files | length) < 300 and (.files | length) > 0
        and all(.files[]; .filename | startswith($d))' "$TMP/pd.json" >/dev/null 2>&1 ||
    { st '.plans.status = "changed"'; save; out stuck plans_pr_changed; }
  st --argjson c "$CHK_IDS" '.plans.checks = $c'
  if merge_pr plans "" "$(jq -r .plans.number "$TMP/st.json")" "$PCOMMIT"; then
    st --arg m "$MERGED" '.plans.status = "merged" | .plans.merge_commit = $m | .plans.merging = null | .plans.owner_merge = false'
    save
  fi
  out wait plans_merging
fi

# Otherwise one eligible approved slice.
for _s in $IDS; do
  [ "$(sf "$_s" '.status')" = approved ] || continue
  pr_view "$(sf "$_s" .pr)" "$TMP/spr.json" || unreachable "slice $_s PR"
  checks "$TMP/spr.json" "$(sf "$_s" .head)" "$(sf "$_s" .authorised_at)"
  case "$CHK" in
    wait) continue ;;
    failed) set_slice "$_s" ci_failed checks; continue ;;
  esac
  receipt "$_s" && [ "$RHEAD" = "$(sf "$_s" .head)" ] || { set_slice "$_s" blocked no_receipt; continue; }
  st --arg s "$_s" --argjson c "$CHK_IDS" '.slices[$s].checks = $c'
  if merge_pr slice "$_s" "$(sf "$_s" .pr)" "$(sf "$_s" .head)"; then
    set_slice "$_s" merged "" "| .merge_commit = \"$MERGED\" | .merging = null | .owner_merge = false"
  fi
  save
  out wait slice_merging
done
save

# Otherwise one start: a recorded start this instance never acted on first.
if [ -n "$RELAUNCH" ]; then
  jq -e --arg s "$RELAUNCH" '.slices[$s].launch.inputs | type == "object"' "$TMP/st.json" >/dev/null ||
    fail "slice $RELAUNCH: a launch intent without its inputs"
  jq -c --arg s "$RELAUNCH" '{slice: $s, inputs: .slices[$s].launch.inputs}' "$TMP/st.json" > "$TMP/start.json" ||
    fail "cannot build the start"
  save
  [ ! -e "$MAINT" ] || out wait maintenance
  out start "$RELAUNCH"
fi
CAPACITY=false
if ! jq -e 'any(.slices[]; .status == "contract")' "$TMP/st.json" >/dev/null; then
  for _s in $IDS; do
    [ "$(sf "$_s" '.status')" = pending ] || continue
    _deps_ok=true; _anc="$(jq -r .plans.merge_commit "$TMP/st.json")"
    for _d in $(jq -r --arg s "$_s" '.slices[] | select(.id == $s) | .depends_on[]' "$TMP/g.json"); do
      [ "$(sf "$_d" '.status')" = merged ] || { _deps_ok=false; break; }
      _anc="$_anc,$(sf "$_d" .merge_commit)"
    done
    [ "$_deps_ok" = true ] || continue
    for _a in $(printf '%s' "$_anc" | tr ',' ' '); do
      on_branch "$_a" || { _deps_ok=false; break; }
    done
    [ "$_deps_ok" = true ] || { set_slice "$_s" blocked deps_not_on_branch; continue; }
    _file="$(jq -r --arg s "$_s" '.slices[] | select(.id == $s) | .file' "$TMP/g.json")"
    _psha="$(jq -r --arg s "$_s" '.slices[] | select(.id == $s) | .plan_sha256' "$TMP/g.json")"
    ghr "$TMP/plan.json" "repos/$REPO/contents/$_file?ref=$TIP" || { set_slice "$_s" blocked plan_changed; continue; }
    _got="$(jq -r 'if .type == "file" and .encoding == "base64" then .content else "" end' "$TMP/plan.json" | tr -d '\n' | base64 -d 2>/dev/null | sha256sum | cut -d' ' -f1)"
    [ "$_got" = "$_psha" ] || { set_slice "$_s" blocked plan_changed; continue; }
    # The next attempt whose branch does not exist yet.
    _pre="$(sf "$_s" .attempt_prefix)"; _n="$(sf "$_s" .attempt)"
    while :; do
      _n=$((_n + 1))
      [ "$_n" -le 99 ] || { set_slice "$_s" blocked attempts_exhausted; continue 2; }
      _rc=0; ghr "$TMP/br.json" "repos/$REPO/git/ref/heads/arb/$_pre$_n" || _rc=$?
      [ "$_rc" -eq 4 ] && break
    done
    _slug="$_pre$_n"; _tok="slice:$_slug"
    _rc=0
    ARB_ADMISSION_LOCK_WAIT="${ARB_ADMISSION_LOCK_WAIT:-30}" sh "$HERE/arb-admission.sh" --reserve --workflow ARB-slice \
      --token "$_tok" --parent "$SELF" --with-review --limit "$MAXF" > "$TMP/adm.json" 2> "$TMP/adm.err" || _rc=$?
    case "$_rc" in
      0) ;;
      2) cat "$TMP/adm.err" >&2; fail "admission refused the reservation as bad input" ;;
      *) cat "$TMP/adm.err" >&2; unreachable "the admission record" ;;
    esac
    # A reservation already held for this exact token and no launch intent:
    # this dispatcher reserved it and stopped before recording the intent (the
    # start was never returned, so nothing was spawned).
    jq -e '.admitted == true or .already == true' "$TMP/adm.json" >/dev/null || { CAPACITY=true; break; }
    _title="$(jq -rn --arg e "$EPIC" --arg s "$_s" '"\($e): \($s)"')"
    st --arg s "$_s" --arg p "$_pre" --argjson n "$_n" '.slices[$s].attempt = $n | .attempts[$p] = ([.attempts[$p] // 0, $n] | max)'
    jq -n --arg s "$_s" --arg slug "$_slug" --arg f "$_file" --arg d "docs/slices/$EPIC" --arg t "$_title" \
      --arg e "$EPIC" --arg run "$INIT_RUN" --arg tok "$_tok" --arg psha "$_psha" --arg anc "$_anc" '
      {slice: $s, inputs: {slug: $slug, plan_path: $f, plans_dir_path: $d, branch_families: "none",
        pr_title: $t, pr_body: "Slice \($s) of epic \($e), dispatched by ARB-epic run \($run).",
        arb_launch: $tok, expect_plan_sha256: $psha, expect_ancestors: $anc, expect_fresh: "true"}}' \
      > "$TMP/start.json" || fail "cannot build the start"
    st --arg s "$_s" --slurpfile i "$TMP/start.json" --arg sp "$SELF" --arg n "$NOW" '
      .slices[$s] |= (.status = "launching" | .blocker = null | .changed_at = $n
                      | .launch = {slug: $i[0].inputs.slug, token: $i[0].inputs.arb_launch, spawner: $sp, at: $n, inputs: $i[0].inputs})'
    save
    [ ! -e "$MAINT" ] || out wait maintenance
    out start "$_s"
  done
fi

# --- 4. the result ----------------------------------------------------------------------
save
jq -e 'all(.slices[]; .status == "merged")' "$TMP/st.json" >/dev/null && out "done" all_merged
jq -e 'any(.slices[]; .status | IN("launching", "running", "approved"))' "$TMP/st.json" >/dev/null && out wait in_flight
[ "$CAPACITY" = false ] || out wait capacity
out stuck no_progress
