#!/usr/bin/env bash
# Canary runner: proves a running Arbitron server still does what pipelines
# depend on. It installs the ARB-canary-* workflows in test/canary/workflows
# through the REST API (create or update, then upload their files and
# validate), triggers each scenario, drives it to a terminal state, checks the
# outcome, and writes one JSON summary.
#
# Usage:
#   test/canary/run.sh --base-url URL [--only NAME] [--with-llm PROFILE]
#                      [--restart-cmd CMD --isolated-server] [--out FILE]
#                      [--timeout SECS] [--lock-file PATH] [--namespace NS]
#                      [--callback-url URL]
#
# Exit status: 0 when every scenario that ran passed and the summary was
# written, 1 otherwise, 2 on a usage error. Needs bash, curl, jq and flock.
# It only ever creates, updates and triggers workflows named ARB-canary-*,
# and pauses, resumes or retries only instances it started itself.
#
# Tuning (environment): CANARY_POLL_INTERVAL (seconds between polls, default
# 2), CANARY_SETTLE_SECONDS (wait before releasing an audit step, so a
# duplicated or orphaned step has time to write, default 8),
# CANARY_HOLD_SECONDS (how long a paused run must stay put, default 5),
# CANARY_RESTART_SETTLE_SECONDS (settle before the
# restart audit, default 30), CANARY_LOCK_FILE (default
# ${TMPDIR:-/tmp}/arbitron-canary.lock), CANARY_WORKFLOWS_DIR (workflow
# definitions, default test/canary/workflows; for tests).
set -uo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
WF_DIR="${CANARY_WORKFLOWS_DIR:-$HERE/workflows}"
SCENARIOS=(nodes loop spawn pause llm restart)
LLM_TOKEN="CANARY-ACK-4729"

POLL="${CANARY_POLL_INTERVAL:-2}"
SETTLE="${CANARY_SETTLE_SECONDS:-8}"
HOLD="${CANARY_HOLD_SECONDS:-5}"
RESTART_SETTLE="${CANARY_RESTART_SETTLE_SECONDS:-30}"
LOCK_FILE="${CANARY_LOCK_FILE:-${TMPDIR:-/tmp}/arbitron-canary.lock}"

usage() {
  sed -n '9,12p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,3\}//' >&2
  echo "scenarios: ${SCENARIOS[*]} (or ARB-canary-<name>)" >&2
  exit 2
}

log() { echo "[canary] $*" >&2; }

BASE_URL="" ONLY="" LLM_PROFILE="" RESTART_CMD="" OUT="" TIMEOUT=300 ISOLATED=0 NS="" NS_SET=0 CALLBACK=""
while [ $# -gt 0 ]; do
  case "$1" in
    --base-url) BASE_URL="${2:-}"; shift 2 || usage ;;
    --only) ONLY="${2:-}"; shift 2 || usage ;;
    --with-llm) LLM_PROFILE="${2:-}"; shift 2 || usage ;;
    --restart-cmd) RESTART_CMD="${2:-}"; shift 2 || usage ;;
    --isolated-server) ISOLATED=1; shift ;;
    --out) OUT="${2:-}"; shift 2 || usage ;;
    --timeout) TIMEOUT="${2:-}"; shift 2 || usage ;;
    --lock-file) LOCK_FILE="${2:-}"; shift 2 || usage ;;
    --namespace) NS="${2:-}"; NS_SET=1; shift 2 || usage ;;
    --callback-url) CALLBACK="${2:-}"; shift 2 || usage ;;
    -h|--help) usage ;;
    *) echo "unknown argument: $1" >&2; usage ;;
  esac
done
[ -n "$BASE_URL" ] || { echo "--base-url is required" >&2; usage; }
case "$TIMEOUT" in ''|*[!0-9]*) echo "--timeout must be whole seconds" >&2; usage ;; esac
# A namespace has no dash, so "ARB-canary-ns-<NS>--<name>" is unambiguous.
if [ "$NS_SET" = 1 ] && ! [[ "$NS" =~ ^[a-z0-9]{1,20}$ ]]; then
  echo "--namespace must be 1-20 lower-case letters and digits" >&2; usage
fi
CALLBACK="${CALLBACK:-$BASE_URL}"
CALLBACK="${CALLBACK%/}"
case "$CALLBACK" in http://*|https://*) ;; *) echo "--callback-url must be an http(s) URL" >&2; usage ;; esac
if [ -n "$RESTART_CMD" ] && [ "$ISOLATED" != 1 ]; then
  echo "--restart-cmd needs --isolated-server: restarting fails EVERY running run on the server," >&2
  echo "so only use it against a server dedicated to canaries" >&2
  usage
fi

SELECTED=("${SCENARIOS[@]}")
if [ -n "$ONLY" ]; then
  short="${ONLY#ARB-canary-}"
  found=""
  for s in "${SCENARIOS[@]}"; do [ "$s" = "$short" ] && found=1; done
  [ -n "$found" ] || { echo "unknown scenario: $ONLY" >&2; usage; }
  SELECTED=("$short")
fi

# One canary run at a time per lock file: concurrent runs would race the
# installs and the restart scenario would kill the other run's instances.
command -v flock >/dev/null || { echo "canary: flock is required" >&2; exit 1; }
exec 9>>"$LOCK_FILE" || { echo "canary: cannot open lock file $LOCK_FILE" >&2; exit 1; }
if ! flock -w "$TIMEOUT" 9; then
  echo "canary: another canary run holds the lock $LOCK_FILE (waited ${TIMEOUT}s)" >&2
  exit 1
fi

API="${BASE_URL%/}/api/v1"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
RESP="$TMP/resp"
RESULTS="$TMP/results.jsonl"
: > "$RESULTS"
echo release > "$TMP/release"

# ---------------------------------------------------------------- HTTP ---

# api METHOD PATH [BODYFILE [CONTENT_TYPE]]: body -> $RESP, status -> $CODE.
CODE=000
api() {
  # -q first: no curl config file; --noproxy: never through a proxy, so the
  # server answering is the one at the URL.
  local args=(-q --noproxy '*' -sS -X "$1" -o "$RESP" -w '%{http_code}' --max-time 30)
  if [ -n "${3:-}" ]; then
    args+=(-H "Content-Type: ${4:-application/json}" --data-binary "@$3")
  fi
  : > "$RESP"
  CODE="$(curl "${args[@]}" "$API$2" 2>/dev/null)" || CODE=000
  case "$CODE" in [0-9][0-9][0-9]) ;; *) CODE=000 ;; esac
}

is_json_object() { jq -e 'type == "object"' "$1" >/dev/null 2>&1; }
is_json_array() { jq -e 'type == "array"' "$1" >/dev/null 2>&1; }
short_body() { head -c 200 "$RESP" | tr '\n' ' '; }
is_uuid() { [[ "$1" =~ ^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$ ]]; }

# ---------------------------------------------------- scenario bookkeeping ---

FAILS=()
CUR_ID=""
NOTE=""
fail() { FAILS+=("$*"); }

# expect FILE JQ EXPECTED LABEL: jq -r of FILE must print EXPECTED.
expect() {
  local got
  got="$(jq -r "$2" "$1" 2>/dev/null)" || got="<unreadable>"
  [ "$got" = "$3" ] || fail "$4: expected '$3', got '${got:0:120}'"
}

# --------------------------------------------------------------- names ---

# wfname BASE: the installed name of a bundled workflow. With a namespace:
# ARB-canary-ns-<NS>--<name>; NS has no dash, so two (namespace, workflow)
# pairs never produce the same name.
wfname() {
  if [ -n "$NS" ]; then echo "ARB-canary-ns-$NS--${1#ARB-canary-}"; else echo "$1"; fi
}

# allowed NAME: the only names this runner may create, update or trigger.
allowed() { [[ "$1" =~ ^ARB-canary-[A-Za-z0-9-]+$ ]]; }

# ------------------------------------------------------------- install ---

# install BASE [PROFILE]: create or update the bundled workflow BASE under
# its namespaced name, upload its files, validate it. Returns 1 (with a
# failure recorded) on any problem.
install() {
  local base="$1" profile="${2:-}" dir="$WF_DIR/$1" name manifest f rel got
  name="$(wfname "$base")"
  manifest="$TMP/$name.workflow.json"
  # Validate the ORIGINAL spawn targets before any rewrite: each must be a
  # string naming a bundled ARB-canary-* workflow. jq must exit 0 (-e: the
  # result must be true), so a malformed manifest or jq error refuses.
  local bundled
  bundled="$(find "$WF_DIR" -mindepth 1 -maxdepth 1 -type d -name 'ARB-canary-*' -printf '%f\n' \
    | jq -R . | jq -sc .)" || { fail "install $name: cannot list bundled workflows"; return 1; }
  if ! jq -e --argjson b "$bundled" '
      [.nodes[] | select(.type == "spawn_workflow") | .config.childWorkflow]
      | all(type == "string" and test("^ARB-canary-[A-Za-z0-9-]+$") and (. as $c | $b | index($c) != null))
    ' "$dir/workflow.json" >/dev/null 2>&1; then
    fail "install $name: a spawn_workflow node does not name a bundled ARB-canary-* workflow; not sending it"; return 1
  fi
  # Namespace the workflow and every ARB-canary-* child it spawns; set the
  # llm profile when given.
  jq --arg ns "$NS" --arg p "$profile" '
    def ren: if $ns == "" then . else "ARB-canary-ns-" + $ns + "--" + ltrimstr("ARB-canary-") end;
    (.name |= ren)
    | (.nodes[] | select(.type == "spawn_workflow" and (.config.childWorkflow | type == "string"))
       | .config.childWorkflow) |= ren
    | if $p != "" then (.nodes[] | select(.type == "llm_call") | .config.model_profile) = $p else . end
  ' "$dir/workflow.json" > "$manifest" 2>/dev/null || { fail "install $name: unreadable manifest"; return 1; }
  got="$(jq -r '.name' "$manifest")"
  if [ "$got" != "$name" ] || ! allowed "$got"; then
    fail "install $name: manifest names '$got', not the allowlisted $name; not sending it"; return 1
  fi
  # Re-check after the rewrite (jq -e: only a true result passes).
  if ! jq -e '[.nodes[] | select(.type == "spawn_workflow") | .config.childWorkflow]
      | all(type == "string" and test("^ARB-canary-[A-Za-z0-9-]+$"))' "$manifest" >/dev/null 2>&1; then
    fail "install $name: a spawn_workflow node has no ARB-canary-* childWorkflow; not sending it"; return 1
  fi
  api GET "/workflows/$name"
  case "$CODE" in
    200) ;;
    404) api POST "/workflows" "$manifest"
         case "$CODE" in
           201) got="$(jq -r '.name? // ""' "$RESP" 2>/dev/null)"
                [ "$got" = "$name" ] || { fail "install $name: create answered for workflow '$got'"; return 1; } ;;
           409) CODE=200 ;; # created concurrently by someone else: update it below
           *) fail "install $name: create returned HTTP $CODE: $(short_body)"; return 1 ;;
         esac ;;
    *) fail "install $name: lookup returned HTTP $CODE"; return 1 ;;
  esac
  if [ "$CODE" = 200 ]; then
    api PUT "/workflows/$name" "$manifest"
    [ "$CODE" = 200 ] || { fail "install $name: update returned HTTP $CODE: $(short_body)"; return 1; }
    got="$(jq -r '.name? // ""' "$RESP" 2>/dev/null)"
    [ "$got" = "$name" ] || { fail "install $name: update answered for workflow '$got'"; return 1; }
  fi
  while IFS= read -r f; do
    rel="${f#"$dir"/}"
    [ "$rel" = workflow.json ] && continue
    api PUT "/workflows/$name/files/$rel" "$f" application/octet-stream
    [ "$CODE" = 200 ] || { fail "install $name: writing $rel returned HTTP $CODE"; return 1; }
  done < <(find "$dir" -type f | sort)
  api POST "/workflows/$name/validate"
  if [ "$CODE" != 200 ] || ! jq -e '.valid == true' "$RESP" >/dev/null 2>&1; then
    fail "install $name: validation failed (HTTP $CODE): $(jq -r '[.errors[]? | .message] | join("; ")' "$RESP" 2>/dev/null || short_body)"
    return 1
  fi
}

# --------------------------------------------------------------- gates ---

# A gated step blocks until the runner uploads gates/<token> into its
# workflow folder. PENDING holds "workflow token" pairs not yet released.
PENDING=()
new_token() { printf 'c%s%s%s' "$(date +%s)" "$$" "$RANDOM"; }

release() { # release WORKFLOW TOKEN
  api PUT "/workflows/$1/files/gates/$2" "$TMP/release" application/octet-stream
  [ "$CODE" = 200 ] || { fail "releasing gate $2 of $1 returned HTTP $CODE"; return 1; }
  local p keep=()
  for p in "${PENDING[@]}"; do [ "$p" = "$1 $2" ] || keep+=("$p"); done
  PENDING=("${keep[@]}")
}

# release_pending: free every gate still held, so a failed scenario's runs
# finish instead of blocking until their gate limit.
release_pending() {
  local p
  for p in "${PENDING[@]}"; do
    api PUT "/workflows/${p% *}/files/gates/${p#* }" "$TMP/release" application/octet-stream
  done
  PENDING=()
}

# ------------------------------------------------------------- running ---

# trigger NAME VARS_JSON: sets ID to the new instance id (a UUID). Not for
# $(...): failures must reach FAILS in this shell.
ID=""
trigger() {
  ID=""
  allowed "$1" || { fail "refusing to trigger '$1': not an ARB-canary-* workflow"; return 1; }
  printf '{"variables":%s}' "$2" > "$TMP/trigger.json"
  api POST "/workflows/$1/trigger" "$TMP/trigger.json"
  if [ "$CODE" != 201 ] && [ "$CODE" != 202 ]; then
    fail "trigger $1: HTTP $CODE: $(short_body)"; return 1
  fi
  local id
  id="$(jq -r 'if type == "object" and (.instanceId | type == "string") then .instanceId else empty end' "$RESP" 2>/dev/null)"
  is_uuid "$id" || { fail "trigger $1: instanceId is not a UUID: $(short_body)"; return 1; }
  ID="$id"
}

# fetch ID: instance -> $TMP/inst.json; 1 when unreadable.
fetch() {
  api GET "/instances/$1"
  [ "$CODE" = 200 ] && jq -e 'type == "object" and (.state | type == "string")' "$RESP" >/dev/null 2>&1 || return 1
  cp "$RESP" "$TMP/inst.json"
}

# guard ID WORKFLOW: before any mutation, the id must be a UUID and the
# server must report that very instance running the expected workflow.
guard() {
  is_uuid "$1" || { fail "refusing to touch '$1': not a UUID"; return 1; }
  fetch "$1" || { fail "refusing to touch $1: instance unreadable (HTTP $CODE)"; return 1; }
  local id wf
  id="$(jq -r '.id // ""' "$TMP/inst.json")"
  wf="$(jq -r '.workflowName // ""' "$TMP/inst.json")"
  [ "$id" = "$1" ] || { fail "refusing to touch $1: server returned instance '$id'"; return 1; }
  [ "$wf" = "$2" ] || { fail "refusing to touch $1: it runs workflow '$wf', not $2"; return 1; }
}

# act ID WORKFLOW ACTION: guarded pause/resume/retry, expecting HTTP 200.
act() {
  guard "$1" "$2" || return 1
  api POST "/instances/$1/$3"
  [ "$CODE" = 200 ] || { fail "$3 $1: HTTP $CODE: $(short_body)"; return 1; }
}

# trace ID: trace -> $TMP/trace.json; 1 (with a failure recorded) when unreadable.
trace() {
  api GET "/instances/$1/trace"
  if [ "$CODE" != 200 ] || ! is_json_array "$RESP"; then
    fail "trace $1: unreadable (HTTP $CODE): $(short_body)"; return 1
  fi
  cp "$RESP" "$TMP/trace.json"
}

state_of() { jq -r '.state' "$TMP/inst.json" 2>/dev/null; }

# wait_terminal ID: poll until completed/failed/cancelled. 1 on timeout.
wait_terminal() {
  local deadline=$(( $(date +%s) + TIMEOUT )) last="(no readable response)"
  while :; do
    if fetch "$1"; then
      last="$(state_of)"
      case "$last" in completed|failed|cancelled) return 0 ;; esac
    else
      last="unreadable response (HTTP $CODE): $(short_body)"
    fi
    if [ "$(date +%s)" -ge "$deadline" ]; then
      fail "$1 timed out after ${TIMEOUT}s waiting for a terminal state (last: $last)"
      return 1
    fi
    sleep "$POLL"
  done
}

# wait_at_node ID NODE: poll until the run is running NODE. The steps the
# runner waits at are gated, so the run cannot move past NODE on its own.
wait_at_node() {
  local deadline=$(( $(date +%s) + TIMEOUT ))
  while :; do
    if fetch "$1"; then
      case "$(state_of)" in
        running) [ "$(jq -r '.currentNodeId // ""' "$TMP/inst.json")" = "$2" ] && return 0 ;;
        completed|failed|cancelled)
          fail "$1 reached '$(state_of)' before it was seen at node $2"; return 1 ;;
      esac
    fi
    if [ "$(date +%s)" -ge "$deadline" ]; then
      fail "$1 timed out after ${TIMEOUT}s waiting to reach node $2"; return 1
    fi
    sleep "$POLL"
  done
}

# expect_completed LABEL: the fetched instance completed and carries variables.
expect_completed() {
  local st
  st="$(state_of)"
  if [ "$st" != completed ]; then
    fail "$1 ended '$st', want completed$(jq -r '(.failedNodeId // empty) | " (failed at " + . + ")"' "$TMP/inst.json" 2>/dev/null)"
    return 1
  fi
  jq -e '.variables | type == "object"' "$TMP/inst.json" >/dev/null 2>&1 || {
    fail "$1 completed without readable variables"; return 1; }
}

# runs NODE: how many trace records exist for NODE.
runs() { jq --arg n "$1" '[.[] | select(.nodeId == $n)] | length' "$TMP/trace.json"; }

# expect_each_once NODE...: every NODE has exactly one trace record.
expect_each_once() {
  local n c
  for n in "$@"; do
    c="$(runs "$n")"
    [ "$c" = 1 ] || fail "node $n has $c trace records, want exactly 1"
  done
}

# finish_audited ID WORKFLOW AUDIT_TOKEN LABEL [SETTLE]: wait at the gated audit step,
# give any duplicated or orphaned step time to write, release the audit,
# then require completion and a ledger with each step exactly once.
finish_audited() {
  wait_at_node "$1" audit || return 1
  sleep "${5:-$SETTLE}"
  release "$2" "$3" || return 1
  wait_terminal "$1" || return 1
  expect_completed "$1" || return 1
  expect "$TMP/inst.json" '.variables.ledger' begin,slow,after,audit \
    "$4: ledger read after the settle (a duplicated or orphaned step adds an entry)"
  trace "$1" || return 1
}

# ----------------------------------------------------------- scenarios ---

scenario_nodes() {
  install ARB-canary-nodes || return
  local path other id ids=() wf
  wf="$(wfname ARB-canary-nodes)"
  for path in left right; do
    other=right; [ "$path" = right ] && other=left
    trigger "$wf" "{\"path\":\"$path\"}" || continue; id="$ID"
    ids+=("$path=$id")
    [ -n "$CUR_ID" ] || CUR_ID="$id"
    wait_terminal "$id" || continue
    expect_completed "$id" || continue
    expect "$TMP/inst.json" '.variables.branch_taken' "$path" "$path run: branch_taken"
    expect "$TMP/inst.json" '.variables.token_copy' canary-token-7 "$path run: script output carried by transform"
    expect "$TMP/inst.json" '.variables.a_result' canary-token-7-a "$path run: parallel_group task a result"
    expect "$TMP/inst.json" '.variables.b_result' canary-token-7-b "$path run: parallel_group task b result"
    expect "$TMP/inst.json" '.variables.outcome' gathered "$path run: group outcome"
    trace "$id" || continue
    [ "$(runs "went-$path")" = 1 ] || fail "$path run: node went-$path did not run exactly once"
    [ "$(runs "went-$other")" = 0 ] || fail "$path run: node went-$other ran on the $path branch"
  done
  NOTE="${ids[*]}"
}

scenario_loop() {
  install ARB-canary-loop || return
  local id
  trigger "$(wfname ARB-canary-loop)" '{"max_passes":3}' || return; id="$ID"
  CUR_ID="$id"
  wait_terminal "$id" || return
  expect_completed "$id" || return
  expect "$TMP/inst.json" '.variables.final_count' 3 "final_count"
  expect "$TMP/inst.json" '.variables.bump.lines' 3 "ledger lines written by the loop body"
  trace "$id" || return
  local n
  for n in bump carry check; do
    [ "$(runs "$n")" = 3 ] || fail "loop node $n ran $(runs "$n") times, want 3"
  done
  expect_each_once init finish
}

# child_check ID LABEL: the child is the expected workflow; leaves it fetched.
child_check() {
  guard "$1" "$(wfname ARB-canary-spawn-child)" || return 1
}

scenario_spawn() {
  install ARB-canary-spawn-child || return
  install ARB-canary-spawn || return
  local id ff awaited st tok want='{"factor":"mapped","gate":"mapped","topic":"mapped"}'
  tok="$(new_token)"
  trigger "$(wfname ARB-canary-spawn)" "{\"topic\":\"canary\",\"ff_gate\":\"$tok\"}" || return; id="$ID"
  PENDING+=("$(wfname ARB-canary-spawn-child) $tok")
  CUR_ID="$id"
  wait_terminal "$id" || return
  expect_completed "$id" || return
  expect "$TMP/inst.json" '.variables.outcome' child_succeeded "awaited child port"
  expect "$TMP/inst.json" '.variables.child_answer' child-saw-canary "childOutput.answer"
  expect "$TMP/inst.json" '.variables.child_doubled' 6 "childOutput.calc.doubled"
  expect "$TMP/inst.json" '.variables["spawn-wait"].childState' completed "awaited childState"
  jq -e --argjson w "$want" '.variables["spawn-ff"].inputSources == $w' "$TMP/inst.json" >/dev/null 2>&1 ||
    fail "fire_and_forget inputSources is not $want: $(jq -c '.variables["spawn-ff"].inputSources' "$TMP/inst.json" 2>/dev/null)"
  ff="$(jq -r '.variables["spawn-ff"].childInstanceId // ""' "$TMP/inst.json")"
  awaited="$(jq -r '.variables["spawn-wait"].childInstanceId // ""' "$TMP/inst.json")"
  NOTE="parent=$id ff_child=$ff awaited_child=$awaited"
  if ! is_uuid "$ff" || ! is_uuid "$awaited" || [ "$ff" = "$awaited" ]; then
    fail "want two distinct child UUIDs, got fire_and_forget='$ff' awaited='$awaited'"; return
  fi
  trace "$id" || return
  jq -e --argjson w "$want" '[.[] | select(.nodeId == "spawn-wait")][0].output.inputSources == $w' \
    "$TMP/trace.json" >/dev/null 2>&1 ||
    fail "awaited spawn inputSources is not $want (an LLM may have prepared inputs): $(jq -c '[.[] | select(.nodeId == "spawn-wait")][0].output.inputSources' "$TMP/trace.json" 2>/dev/null)"
  # The fire-and-forget child is gated: it must still be running now that
  # the parent has completed, or the spawn did not run asynchronously.
  child_check "$ff" || return
  st="$(state_of)"
  case "$st" in
    running|queued) ;;
    *) fail "fire_and_forget child already '$st' when the parent completed (spawn was not asynchronous)"; return ;;
  esac
  child_check "$awaited" || return
  expect_completed "awaited child $awaited" || return
  release "$(wfname ARB-canary-spawn-child)" "$tok" || return
  wait_terminal "$ff" || return
  expect_completed "fire_and_forget child $ff" || return
  expect "$TMP/inst.json" '.variables.answer' child-saw-ff-canary "fire_and_forget child answer"
  expect "$TMP/inst.json" '.variables.calc.doubled' 10 "fire_and_forget child calc.doubled"
}

# start_gated WORKFLOW: trigger a gated run; sets ID, GATE, AUDIT. The run
# gets the callback URL and its own workflow name, so its gated step can
# report arrival over REST.
GATE="" AUDIT=""
start_gated() {
  GATE="$(new_token)g" AUDIT="$(new_token)a"
  trigger "$1" "{\"gate\":\"$GATE\",\"audit_gate\":\"$AUDIT\",\"api\":\"$CALLBACK\",\"wf\":\"$1\"}" || return 1
  PENDING+=("$1 $GATE" "$1 $AUDIT")
}

# wait_arrived ID WORKFLOW TOKEN: wait until the gated step itself uploaded
# arrived/<TOKEN>, which its script does right before blocking on the gate.
# From then on the step is in flight and cannot finish on its own.
wait_arrived() {
  local deadline=$(( $(date +%s) + TIMEOUT ))
  while :; do
    api GET "/workflows/$2/files/arrived/$3"
    [ "$CODE" = 200 ] && return 0
    if fetch "$1"; then
      case "$(state_of)" in
        completed|failed|cancelled) fail "$1 reached '$(state_of)' before its gated step reported arrival"; return 1 ;;
      esac
    fi
    if [ "$(date +%s)" -ge "$deadline" ]; then
      fail "$1: gated step never reported arrival within ${TIMEOUT}s (no arrived/$3)"; return 1
    fi
    sleep "$POLL"
  done
}

# pause_now ID WORKFLOW: pause and confirm the run is paused.
pause_now() {
  act "$1" "$2" pause || return 1
  if ! fetch "$1" || [ "$(state_of)" != paused ]; then fail "$1 not paused after pause"; return 1; fi
}

scenario_pause() {
  local wf id1 id2 deadline hold_end
  wf="$(wfname ARB-canary-pause)"
  install ARB-canary-pause || return

  # Hold: pause while the gated step runs, release it, and check the run
  # stays paused at the node boundary for the hold window.
  start_gated "$wf" || return; id1="$ID"
  CUR_ID="$id1"
  wait_arrived "$id1" "$wf" "$GATE" || return
  pause_now "$id1" "$wf" || return
  release "$wf" "$GATE" || return
  deadline=$(( $(date +%s) + TIMEOUT ))
  while :; do
    trace "$id1" || return
    [ "$(jq '[.[] | select(.nodeId == "slow" and .status == "succeeded")] | length' "$TMP/trace.json")" -ge 1 ] && break
    if [ "$(date +%s)" -ge "$deadline" ]; then fail "released slow step never finished while paused"; return; fi
    sleep "$POLL"
  done
  hold_end=$(( $(date +%s) + HOLD ))
  while :; do
    if ! fetch "$id1" || [ "$(state_of)" != paused ]; then
      fail "$id1 left paused on its own at the node boundary (state: $(state_of))"; return
    fi
    trace "$id1" || return # read after the paused check, so nothing slips between
    [ "$(runs after)" = 0 ] || { fail "node 'after' ran while paused"; return; }
    [ "$(date +%s)" -ge "$hold_end" ] && break
    sleep "$POLL"
  done
  act "$id1" "$wf" resume || return
  finish_audited "$id1" "$wf" "$AUDIT" hold || return
  expect_each_once begin slow after audit finish

  # Early resume: pause and resume while the gated step is still blocked,
  # then release it. The run must not execute any step twice.
  start_gated "$wf" || return; id2="$ID"
  wait_arrived "$id2" "$wf" "$GATE" || return
  pause_now "$id2" "$wf" || return
  act "$id2" "$wf" resume || return
  if ! fetch "$id2" || [ "$(state_of)" = paused ]; then fail "$id2 still paused after resume"; return; fi
  release "$wf" "$GATE" || return
  finish_audited "$id2" "$wf" "$AUDIT" "early resume" || return
  expect_each_once begin slow after audit finish
  NOTE="hold=$id1 early_resume=$id2"
}

scenario_llm() {
  install ARB-canary-llm "$LLM_PROFILE" || return
  local id reply
  trigger "$(wfname ARB-canary-llm)" '{}' || return; id="$ID"
  CUR_ID="$id"
  wait_terminal "$id" || return
  expect_completed "$id" || return
  # A plain-text reply is stored as {"response": "<text>"}.
  reply="$(jq -r '.variables.ask.response? // empty | strings' "$TMP/inst.json" 2>/dev/null)"
  [[ "$reply" == *"$LLM_TOKEN"* ]] ||
    { fail "llm_call response does not contain $LLM_TOKEN: '$(jq -c '.variables.ask' "$TMP/inst.json" 2>/dev/null | head -c 120)'"; return; }
  NOTE="profile=$LLM_PROFILE reply=${reply:0:40}"
}

wait_healthy() {
  local deadline=$(( $(date +%s) + TIMEOUT ))
  while :; do
    api GET /health
    [ "$CODE" = 200 ] && is_json_object "$RESP" && return 0
    if [ "$(date +%s)" -ge "$deadline" ]; then
      fail "server health did not return within ${TIMEOUT}s of the restart (last HTTP $CODE)"; return 1
    fi
    sleep "$POLL"
  done
}

# base_port: the TCP port of --base-url when its host is loopback; 1 otherwise.
base_port() {
  local rest host port
  rest="${BASE_URL#*://}"; rest="${rest%%/*}"
  case "$rest" in
    \[::1\]:*) host="[::1]"; port="${rest##*:}" ;;
    *:*) host="${rest%:*}"; port="${rest##*:}" ;;
    *) host="$rest"; port=80; [[ "$BASE_URL" == https://* ]] && port=443 ;;
  esac
  case "$host" in 127.0.0.1|localhost|"[::1]") ;; *) return 1 ;; esac
  [[ "$port" =~ ^[0-9]+$ ]] || return 1
  echo "$port"
}

# listener_pid PORT: pid of the process listening on PORT on this host.
listener_pid() {
  ss -Hltnp "sport = :$1" 2>/dev/null | grep -o 'pid=[0-9]*' | head -1 | cut -d= -f2
}

scenario_restart() {
  local wf id rc st failed_at old_pid new_pid port served_before served_after
  wf="$(wfname ARB-canary-restart)"
  # The restart is tied to the server serving --base-url: that needs a
  # loopback URL, so the listener's pid can be read on this host.
  if ! port="$(base_port)"; then
    fail "restart needs a loopback --base-url (127.0.0.1, localhost or [::1]) to tie pids to the server"; return
  fi
  command -v ss >/dev/null || { fail "restart needs ss to find the server's pid"; return; }
  install ARB-canary-restart || return
  start_gated "$wf" || return; id="$ID"
  CUR_ID="$id"
  wait_arrived "$id" "$wf" "$GATE" || return
  # Crash recovery fails EVERY run that is running at startup. Refuse unless
  # this canary's run is the only one.
  api GET "/instances?state=running&includeDismissed=true&limit=500"
  if [ "$CODE" != 200 ] || ! is_json_array "$RESP"; then
    fail "cannot list running instances (HTTP $CODE); not restarting"; return
  fi
  if ! jq -e --arg id "$id" 'length == 1 and (.[0] | type == "object" and .id == $id)' "$RESP" >/dev/null 2>&1; then
    fail "server not isolated: the running instances must be exactly this canary's run, got $(jq -c '[.[] | .id? // "?"]' "$RESP" 2>/dev/null | head -c 200); not restarting"
    return
  fi
  guard "$id" "$wf" || return
  served_before="$(listener_pid "$port")"
  [ -n "$served_before" ] || { fail "cannot find the pid serving port $port; not restarting"; return; }
  log "restart: running restart command"
  # fd 9 (the canary lock) is closed for the command: a server it starts
  # must not keep the lock. Output goes to a file, not a pipe, so a
  # backgrounded child cannot hold the runner.
  bash -c "$RESTART_CMD" > "$TMP/restart.out" 9>&-
  rc=$?
  cat "$TMP/restart.out" >&2
  [ "$rc" = 0 ] || { fail "restart command exited $rc"; return; }
  # Proof of a real restart: the command reports the server's pid before
  # and after; the old one must be gone and the new one alive.
  old_pid="$(sed -n 's/^ARB_CANARY_OLD_PID=\([0-9][0-9]*\)$/\1/p' "$TMP/restart.out" | tail -1)"
  new_pid="$(sed -n 's/^ARB_CANARY_NEW_PID=\([0-9][0-9]*\)$/\1/p' "$TMP/restart.out" | tail -1)"
  if [ -z "$old_pid" ] || [ -z "$new_pid" ]; then
    fail "restart command must print ARB_CANARY_OLD_PID=<pid> and ARB_CANARY_NEW_PID=<pid>"; return
  fi
  [ "$old_pid" != "$new_pid" ] || { fail "old and new server pid are both $old_pid: no restart"; return; }
  [ "$old_pid" = "$served_before" ] ||
    { fail "old pid $old_pid was not serving port $port (pid $served_before was)"; return; }
  if kill -0 "$old_pid" 2>/dev/null; then fail "old server pid $old_pid is still alive"; return; fi
  wait_healthy || return
  kill -0 "$new_pid" 2>/dev/null || { fail "new server pid $new_pid is not running"; return; }
  served_after="$(listener_pid "$port")"
  [ "$served_after" = "$new_pid" ] ||
    { fail "new pid $new_pid is not serving port $port (pid '${served_after}' is)"; return; }
  guard "$id" "$wf" || return
  st="$(state_of)"
  failed_at="$(jq -r '.failedNodeId // ""' "$TMP/inst.json")"
  # Startup crash recovery (Engine.RecoverCrashedInstances) marks a run that
  # was running as failed at its current node; retry resumes from there.
  if [ "$st" != failed ]; then
    fail "post-restart state is '$st', want 'failed' (set by crash recovery)"; return
  fi
  [ "$failed_at" = slow ] || { fail "post-restart failedNodeId is '$failed_at', want 'slow' (the interrupted step)"; return; }
  act "$id" "$wf" retry || return
  # The gate is released only now, so the slow step can only succeed as the
  # retried attempt.
  wait_at_node "$id" slow || return
  release "$wf" "$GATE" || return
  finish_audited "$id" "$wf" "$AUDIT" restart "$RESTART_SETTLE" || return
  local ok
  ok="$(jq '[.[] | select(.nodeId == "slow" and .status == "succeeded")] | length' "$TMP/trace.json")"
  [ "$ok" = 1 ] || fail "interrupted step slow succeeded $ok times after the retry, want 1"
  expect_each_once begin after audit finish
  NOTE="post-restart state failed at slow; retried to completed"
}

# ---------------------------------------------------------------- main ---

STARTED_AT="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
BUILD=null
HEALTHY=1
HEALTH_ERR=""
api GET /health
if [ "$CODE" = 200 ] && is_json_object "$RESP"; then
  BUILD="$(jq -c '.version // .build // .commit // null' "$RESP")" || BUILD=null
else
  HEALTHY=0
  HEALTH_ERR="server not healthy: GET /api/v1/health returned HTTP $CODE"
  log "$HEALTH_ERR"
fi

RECORD_FAILED=0
record() { # record NAME STATUS ID DURATION DETAIL
  jq -nc --arg name "$1" --arg status "$2" --arg id "$3" --argjson d "$4" --arg detail "$5" \
    '{name: $name, status: $status, instance_id: (if $id == "" then null else $id end), duration_s: $d, detail: $detail}' \
    >> "$RESULTS" || { RECORD_FAILED=1; log "could not record the result of $1"; }
}

for s in "${SELECTED[@]}"; do
  name="ARB-canary-$s"
  if [ "$s" = llm ] && [ -z "$LLM_PROFILE" ]; then
    record "$name" skipped "" 0 "opt-in: pass --with-llm PROFILE"; log "$s: skipped"; continue
  fi
  if [ "$s" = restart ] && [ -z "$RESTART_CMD" ]; then
    record "$name" skipped "" 0 "opt-in: pass --restart-cmd CMD --isolated-server"; log "$s: skipped"; continue
  fi
  if [ "$HEALTHY" = 0 ]; then
    record "$name" fail "" 0 "$HEALTH_ERR"; log "$s: fail"; continue
  fi
  FAILS=() CUR_ID="" NOTE="" PENDING=()
  t0="$(date +%s)"
  log "$s: running"
  "scenario_$s"
  release_pending
  dur=$(( $(date +%s) - t0 ))
  if [ "${#FAILS[@]}" -eq 0 ]; then
    record "$name" pass "$CUR_ID" "$dur" "$NOTE"; log "$s: pass (${dur}s)"
  else
    detail="$(printf '%s; ' "${FAILS[@]}")"
    record "$name" fail "$CUR_ID" "$dur" "${detail%; }${NOTE:+ [$NOTE]}"; log "$s: FAIL (${dur}s): ${detail%; }"
  fi
done

if ! SUMMARY="$(jq -s --arg server "$BASE_URL" --argjson build "$BUILD" --arg started "$STARTED_AT" \
  --arg ns "$NS" '{server: $server, build: $build, started_at: $started,
    namespace: (if $ns == "" then null else $ns end), scenarios: .,
    pass: all(.[]; .status != "fail")}' "$RESULTS")" || [ -z "$SUMMARY" ]; then
  log "cannot build the summary"; exit 1
fi
if [ "$RECORD_FAILED" = 1 ] || [ "$(jq '.scenarios | length' <<<"$SUMMARY")" != "${#SELECTED[@]}" ]; then
  log "summary is missing scenario results"; exit 1
fi
if [ -n "$OUT" ]; then
  if ! { printf '%s\n' "$SUMMARY" > "$OUT"; } 2>/dev/null; then
    log "cannot write the summary to $OUT"; exit 1
  fi
else
  printf '%s\n' "$SUMMARY" || exit 1
fi
[ "$(jq -r .pass <<<"$SUMMARY")" = true ]
