#!/usr/bin/env bash
# Canary runner: proves a running Arbitron server still does what pipelines
# depend on. It installs the ARB-canary-* workflows in test/canary/workflows
# through the REST API (create or update, then upload their files and
# validate), triggers each scenario, polls it to a terminal state, checks the
# outcome, and writes one JSON summary.
#
# Usage:
#   test/canary/run.sh --base-url URL [--only NAME] [--with-llm PROFILE]
#                      [--restart-cmd CMD] [--out FILE] [--timeout SECS]
#
# Exit status: 0 when every scenario that ran passed, 1 otherwise, 2 on a
# usage error. Needs bash, curl and jq. It only ever creates, updates and
# triggers workflows named ARB-canary-*.
#
# Tuning (environment): CANARY_POLL_INTERVAL (seconds between polls, default
# 2), CANARY_SETTLE_SECONDS (wait after an early resume before re-reading the
# trace, default 8).
set -uo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
WF_DIR="$HERE/workflows"
SCENARIOS=(nodes loop spawn pause llm restart)

POLL="${CANARY_POLL_INTERVAL:-2}"
SETTLE="${CANARY_SETTLE_SECONDS:-8}"

usage() {
  sed -n '9,10p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,3\}//' >&2
  echo "scenarios: ${SCENARIOS[*]} (or ARB-canary-<name>)" >&2
  exit 2
}

log() { echo "[canary] $*" >&2; }

BASE_URL="" ONLY="" LLM_PROFILE="" RESTART_CMD="" OUT="" TIMEOUT=300
while [ $# -gt 0 ]; do
  case "$1" in
    --base-url) BASE_URL="${2:-}"; shift 2 || usage ;;
    --only) ONLY="${2:-}"; shift 2 || usage ;;
    --with-llm) LLM_PROFILE="${2:-}"; shift 2 || usage ;;
    --restart-cmd) RESTART_CMD="${2:-}"; shift 2 || usage ;;
    --out) OUT="${2:-}"; shift 2 || usage ;;
    --timeout) TIMEOUT="${2:-}"; shift 2 || usage ;;
    -h|--help) usage ;;
    *) echo "unknown argument: $1" >&2; usage ;;
  esac
done
[ -n "$BASE_URL" ] || { echo "--base-url is required" >&2; usage; }
case "$TIMEOUT" in ''|*[!0-9]*) echo "--timeout must be whole seconds" >&2; usage ;; esac

SELECTED=("${SCENARIOS[@]}")
if [ -n "$ONLY" ]; then
  short="${ONLY#ARB-canary-}"
  found=""
  for s in "${SCENARIOS[@]}"; do [ "$s" = "$short" ] && found=1; done
  [ -n "$found" ] || { echo "unknown scenario: $ONLY" >&2; usage; }
  SELECTED=("$short")
fi

API="${BASE_URL%/}/api/v1"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
RESP="$TMP/resp"
RESULTS="$TMP/results.jsonl"
: > "$RESULTS"

# ---------------------------------------------------------------- HTTP ---

# api METHOD PATH [BODYFILE]: response body -> $RESP, status -> $CODE.
CODE=000
api() {
  local args=(-sS -X "$1" -o "$RESP" -w '%{http_code}' --max-time 30)
  if [ -n "${3:-}" ]; then
    args+=(-H 'Content-Type: application/json' --data-binary "@$3")
  fi
  : > "$RESP"
  CODE="$(curl "${args[@]}" "$API$2" 2>/dev/null)" || CODE=000
  case "$CODE" in [0-9][0-9][0-9]) ;; *) CODE=000 ;; esac
}

is_json_object() { jq -e 'type == "object"' "$1" >/dev/null 2>&1; }
is_json_array() { jq -e 'type == "array"' "$1" >/dev/null 2>&1; }
short_body() { head -c 200 "$RESP" | tr '\n' ' '; }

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

# ------------------------------------------------------------- install ---

# install NAME [PROFILE]: create or update the workflow, upload its files,
# validate it. Returns 1 (with a failure recorded) on any problem.
install() {
  local name="$1" profile="${2:-}" dir="$WF_DIR/$1" manifest f rel
  manifest="$dir/workflow.json"
  if [ -n "$profile" ]; then
    manifest="$TMP/$name.workflow.json"
    jq --arg p "$profile" '(.nodes[] | select(.type == "llm_call") | .config.model_profile) = $p' \
      "$dir/workflow.json" > "$manifest"
  fi
  api GET "/workflows/$name"
  case "$CODE" in
    200) api PUT "/workflows/$name" "$manifest"
         [ "$CODE" = 200 ] || { fail "install $name: update returned HTTP $CODE: $(short_body)"; return 1; } ;;
    404) api POST "/workflows" "$manifest"
         [ "$CODE" = 201 ] || { fail "install $name: create returned HTTP $CODE: $(short_body)"; return 1; } ;;
    *) fail "install $name: lookup returned HTTP $CODE"; return 1 ;;
  esac
  while IFS= read -r f; do
    rel="${f#"$dir"/}"
    [ "$rel" = workflow.json ] && continue
    CODE="$(curl -sS -X PUT -o "$RESP" -w '%{http_code}' --max-time 30 \
      --data-binary "@$f" "$API/workflows/$name/files/$rel" 2>/dev/null)" || CODE=000
    [ "$CODE" = 200 ] || { fail "install $name: writing $rel returned HTTP $CODE"; return 1; }
  done < <(find "$dir" -type f | sort)
  api POST "/workflows/$name/validate"
  if [ "$CODE" != 200 ] || ! jq -e '.valid == true' "$RESP" >/dev/null 2>&1; then
    fail "install $name: validation failed (HTTP $CODE): $(jq -r '[.errors[]? | .message] | join("; ")' "$RESP" 2>/dev/null || short_body)"
    return 1
  fi
}

# ------------------------------------------------------------- running ---

# trigger NAME VARS_JSON: sets ID to the new instance id. Not for $(...):
# failures must reach FAILS in this shell.
ID=""
trigger() {
  ID=""
  printf '{"variables":%s}' "$2" > "$TMP/trigger.json"
  api POST "/workflows/$1/trigger" "$TMP/trigger.json"
  if [ "$CODE" != 201 ] && [ "$CODE" != 202 ]; then
    fail "trigger $1: HTTP $CODE: $(short_body)"; return 1
  fi
  local id
  id="$(jq -r 'if type == "object" and (.instanceId | type == "string") and .instanceId != "" then .instanceId else empty end' "$RESP" 2>/dev/null)"
  [ -n "$id" ] || { fail "trigger $1: no instanceId in response: $(short_body)"; return 1; }
  ID="$id"
}

# fetch ID: instance -> $TMP/inst.json; 1 when unreadable.
fetch() {
  api GET "/instances/$1"
  [ "$CODE" = 200 ] && jq -e 'type == "object" and (.state | type == "string")' "$RESP" >/dev/null 2>&1 || return 1
  cp "$RESP" "$TMP/inst.json"
}

# trace ID: trace -> $TMP/trace.json; 1 (with a failure recorded) when unreadable.
trace() {
  api GET "/instances/$1/trace"
  if [ "$CODE" != 200 ] || ! is_json_array "$RESP"; then
    fail "trace $1: unreadable (HTTP $CODE): $(short_body)"; return 1
  fi
  cp "$RESP" "$TMP/trace.json"
}

state_of() { jq -r '.state' "$TMP/inst.json"; }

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

# wait_at_node ID NODE: poll until the run is running NODE. 1 otherwise.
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

# expect_completed: the fetched instance completed and carries variables.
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

# ----------------------------------------------------------- scenarios ---

scenario_nodes() {
  install ARB-canary-nodes || return
  local path other id ids=()
  for path in left right; do
    other=right; [ "$path" = right ] && other=left
    trigger ARB-canary-nodes "{\"path\":\"$path\"}" || continue; id="$ID"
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
  trigger ARB-canary-loop '{"max_passes":3}' || return; id="$ID"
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

scenario_spawn() {
  install ARB-canary-spawn-child || return
  install ARB-canary-spawn || return
  local id ff awaited
  trigger ARB-canary-spawn '{"topic":"canary"}' || return; id="$ID"
  CUR_ID="$id"
  wait_terminal "$id" || return
  expect_completed "$id" || return
  expect "$TMP/inst.json" '.variables.outcome' child_succeeded "awaited child port"
  expect "$TMP/inst.json" '.variables.child_answer' child-saw-canary "childOutput.answer"
  expect "$TMP/inst.json" '.variables.child_doubled' 6 "childOutput.calc.doubled"
  expect "$TMP/inst.json" '.variables["spawn-wait"].childState' completed "awaited childState"
  expect "$TMP/inst.json" '.variables.ff_topic_source' mapped "fire_and_forget inputSources.topic"
  ff="$(jq -r '.variables.ff_child_id // empty' "$TMP/inst.json")"
  awaited="$(jq -r '.variables["spawn-wait"].childInstanceId // "?"' "$TMP/inst.json")"
  trace "$id" || return
  local srcs
  srcs="$(jq -c '[.[] | select(.nodeId == "spawn-wait")][0].output.inputSources // null' "$TMP/trace.json")"
  [ "$srcs" = '{"factor":"mapped","topic":"mapped"}' ] ||
    fail "awaited spawn inputSources not all mapped (an LLM may have prepared inputs): $srcs"
  if [ -z "$ff" ]; then fail "no fire_and_forget childInstanceId"; return; fi
  wait_terminal "$ff" || return
  expect_completed "fire_and_forget child $ff" || return
  expect "$TMP/inst.json" '.variables.answer' child-saw-ff-canary "fire_and_forget child answer"
  expect "$TMP/inst.json" '.variables.calc.doubled' 10 "fire_and_forget child calc.doubled"
  NOTE="parent=$id ff_child=$ff awaited_child=$awaited"
}

# pause_check ID: completed, every node once, ledger shows 3 step runs.
pause_check() {
  wait_terminal "$1" || return 1
  expect_completed "$1" || return 1
  expect "$TMP/inst.json" '.variables.ticks' 3 "$2: ledger lines (a duplicated step adds lines)"
  trace "$1" || return 1
  expect_each_once begin slow after finish
}

scenario_pause() {
  install ARB-canary-pause || return
  local id1 id2 deadline
  # Hold: pause during the slow step, let it finish, check nothing moves.
  trigger ARB-canary-pause '{"sleep_seconds":6}' || return; id1="$ID"
  CUR_ID="$id1"
  wait_at_node "$id1" slow || return
  api POST "/instances/$id1/pause"
  [ "$CODE" = 200 ] || { fail "pause $id1: HTTP $CODE: $(short_body)"; return; }
  if ! fetch "$id1" || [ "$(state_of)" != paused ]; then fail "$id1 not paused after pause"; return; fi
  deadline=$(( $(date +%s) + TIMEOUT ))
  while :; do
    trace "$id1" || return
    [ "$(jq '[.[] | select(.nodeId == "slow" and .status == "succeeded")] | length' "$TMP/trace.json")" -ge 1 ] && break
    if [ "$(date +%s)" -ge "$deadline" ]; then fail "in-flight slow step never finished while paused"; return; fi
    sleep "$POLL"
  done
  if ! fetch "$id1" || [ "$(state_of)" != paused ]; then
    fail "$id1 left paused on its own (state: $(state_of 2>/dev/null))"
  fi
  [ "$(runs after)" = 0 ] || fail "node 'after' ran while paused"
  api POST "/instances/$id1/resume"
  [ "$CODE" = 200 ] || { fail "resume $id1: HTTP $CODE: $(short_body)"; return; }
  pause_check "$id1" "hold" || return

  # Early resume: pause and resume while the slow step is still running.
  trigger ARB-canary-pause '{"sleep_seconds":6}' || return; id2="$ID"
  wait_at_node "$id2" slow || return
  api POST "/instances/$id2/pause"
  [ "$CODE" = 200 ] || { fail "pause $id2: HTTP $CODE: $(short_body)"; return; }
  api POST "/instances/$id2/resume"
  [ "$CODE" = 200 ] || { fail "resume $id2: HTTP $CODE: $(short_body)"; return; }
  wait_terminal "$id2" || return
  sleep "$SETTLE" # give a duplicated chain time to show up
  pause_check "$id2" "early resume"
  NOTE="hold=$id1 early_resume=$id2"
}

scenario_llm() {
  install ARB-canary-llm "$LLM_PROFILE" || return
  local id
  trigger ARB-canary-llm '{}' || return; id="$ID"
  CUR_ID="$id"
  wait_terminal "$id" || return
  expect_completed "$id" || return
  local reply
  reply="$(jq -r '.variables.ask // empty | if type == "string" then . else tojson end' "$TMP/inst.json" 2>/dev/null)"
  [ -n "${reply// /}" ] || { fail "llm_call returned an empty reply"; return; }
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

scenario_restart() {
  install ARB-canary-restart || return
  local id rc st
  trigger ARB-canary-restart '{"sleep_seconds":30}' || return; id="$ID"
  CUR_ID="$id"
  wait_at_node "$id" slow || return
  log "restart: running restart command"
  bash -c "$RESTART_CMD" >&2
  rc=$?
  [ "$rc" = 0 ] || { fail "restart command exited $rc"; return; }
  wait_healthy || return
  fetch "$id" || { fail "$id unreadable after restart (HTTP $CODE): $(short_body)"; return; }
  st="$(state_of)"
  # Startup crash recovery marks every run that was running as failed
  # (Engine.RecoverCrashedInstances); retry resumes it from the failed node.
  if [ "$st" != failed ]; then
    fail "post-restart state is '$st', want 'failed' (set by crash recovery)"; return
  fi
  api POST "/instances/$id/retry"
  [ "$CODE" = 200 ] || { fail "retry $id: HTTP $CODE: $(short_body)"; return; }
  wait_terminal "$id" || return
  expect_completed "$id" || return
  expect "$TMP/inst.json" '.variables.after.lines' 3 "ledger lines (an orphaned or duplicated step adds lines)"
  trace "$id" || return
  expect_each_once begin after
  NOTE="post-restart state failed; retried to completed"
}

# ---------------------------------------------------------------- main ---

STARTED_AT="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
BUILD=null
HEALTHY=1
api GET /health
if [ "$CODE" = 200 ] && is_json_object "$RESP"; then
  BUILD="$(jq -c '.version // .build // .commit // null' "$RESP")"
else
  HEALTHY=0
  HEALTH_ERR="server not healthy: GET /api/v1/health returned HTTP $CODE"
  log "$HEALTH_ERR"
fi

record() { # record NAME STATUS ID DURATION DETAIL
  jq -nc --arg name "$1" --arg status "$2" --arg id "$3" --argjson d "$4" --arg detail "$5" \
    '{name: $name, status: $status, instance_id: (if $id == "" then null else $id end), duration_s: $d, detail: $detail}' \
    >> "$RESULTS"
}

for s in "${SELECTED[@]}"; do
  name="ARB-canary-$s"
  if [ "$s" = llm ] && [ -z "$LLM_PROFILE" ]; then
    record "$name" skipped "" 0 "opt-in: pass --with-llm PROFILE"; log "$s: skipped"; continue
  fi
  if [ "$s" = restart ] && [ -z "$RESTART_CMD" ]; then
    record "$name" skipped "" 0 "opt-in: pass --restart-cmd CMD"; log "$s: skipped"; continue
  fi
  if [ "$HEALTHY" = 0 ]; then
    record "$name" fail "" 0 "$HEALTH_ERR"; log "$s: fail"; continue
  fi
  FAILS=() CUR_ID="" NOTE=""
  t0="$(date +%s)"
  log "$s: running"
  "scenario_$s"
  dur=$(( $(date +%s) - t0 ))
  if [ "${#FAILS[@]}" -eq 0 ]; then
    record "$name" pass "$CUR_ID" "$dur" "$NOTE"; log "$s: pass (${dur}s)"
  else
    detail="$(printf '%s; ' "${FAILS[@]}")"
    record "$name" fail "$CUR_ID" "$dur" "${detail%; }${NOTE:+ [$NOTE]}"; log "$s: FAIL (${dur}s): ${detail%; }"
  fi
done

SUMMARY="$(jq -s --arg server "$BASE_URL" --argjson build "$BUILD" --arg started "$STARTED_AT" \
  '{server: $server, build: $build, started_at: $started, scenarios: .,
    pass: all(.[]; .status != "fail")}' "$RESULTS")"
if [ -n "$OUT" ]; then printf '%s\n' "$SUMMARY" > "$OUT"; else printf '%s\n' "$SUMMARY"; fi
[ "$(jq -r .pass <<<"$SUMMARY")" = true ]
