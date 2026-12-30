#!/usr/bin/env bats
# promote-prod.sh Task 14: hold, pause, cascades, sweep and drain, against a
# disposable server (tests/ops/promote-disposable.bash). Plan:
# docs/plans/2026-12-09-promote-prod-build.md, Task 14.

load promote-disposable

setup_file() { disposable_build; }
teardown() { disposable_down "$D" 2>/dev/null || true; }

setup() {
  D="$BATS_TEST_TMPDIR/d"
  mkdir -p "$D"
}

# up: the disposable server, promote-prod.sh sourced against it, a promotion
# directory, and the prod path's bindings (SRV_PORT, SRV_PID, SRV_DB).
up() {
  # The server's layout browser is a resident child once a workflow is
  # arranged; whether the drain counts it is DR-028. Off here, except where
  # a test turns it on.
  DISPOSABLE_ENV="${DISPOSABLE_ENV-ARBITRON_LAYOUT_BROWSERPATH=/nonexistent/chrome}" disposable_up "$D"
  _disposable_workflow "$D" parent '{"name":"parent","description":"promote-drain","author":"promote-drain","inputs":[],"nodes":[{"id":"spawn","type":"spawn_workflow","entrypoint":true,"label":"Spawn","config":{"childWorkflow":"waiter","spawnMode":"fire_and_forget","inputs":{}}},{"id":"run","type":"script","label":"Run","config":{"scriptFile":"run.sh","timeoutSeconds":120}}],"edges":[{"source":"spawn","target":"run"}]}' \
    run.sh $'#!/bin/sh\nsleep 30\necho "{}"'
  # brief: a script that outlives several sweeps, even on a slow machine, then a
  # second node, so a pause landing during the script leaves the instance paused
  # when it ends.
  _disposable_workflow "$D" brief '{"name":"brief","description":"promote-drain","author":"promote-drain","inputs":[],"nodes":[{"id":"run","type":"script","entrypoint":true,"label":"Run","config":{"scriptFile":"run.sh","timeoutSeconds":120}},{"id":"after","type":"script","label":"After","config":{"scriptFile":"run.sh","timeoutSeconds":120}}],"edges":[{"source":"run","target":"after"}]}' \
    run.sh $'#!/bin/sh\nsleep 30\necho "{}"'
  export PROMOTE_ROOT="$BATS_TEST_TMPDIR/promote" PROMOTE_PROC=/proc
  mkdir -p "$PROMOTE_ROOT/p1"
  PROMOTE_SOURCE_ONLY=1 source "$BATS_TEST_DIRNAME/../../scripts/ops/promote-prod.sh"
  OWNER_REPORT_ARMED=1 # bats owns the EXIT trap; the hook's own tests arm it for real in a subshell
  PROMOTE_DIR="$PROMOTE_ROOT/p1"
  SRV_PORT="$(cat "$D/port")" SRV_PID="$(cat "$D/pid")" SRV_DB="$D/home/.arbitron/data/arbitron.db"
  FLAG="$D/home/.arbitron/maintenance"
}

# srv_browser: the layout browser the disposable server's own config
# resolve reports, run with the server's environment (decision 0074).
srv_browser() {
  ( cd "$D" && env -i PATH="$PATH" HOME="$D/home" TMPDIR="$D/tmp" ${DISPOSABLE_ENV:-} \
      "$BATS_FILE_TMPDIR/arbitron" config resolve --config "$D/config.yaml" ) | jq -r .layout.browser
}

trigger() { disposable_api "$D" POST "/api/v1/workflows/$1/trigger" '{}' | cut -d' ' -f2- | jq -r '.instanceId'; }
state() { disposable_api "$D" GET "/api/v1/instances/$1" | cut -d' ' -f2- | jq -r .state; }
child_of() { disposable_api "$D" GET '/api/v1/instances?limit=100' | cut -d' ' -f2- | jq -r --arg p "$1" '.[] | select(.parentInstanceId == $p) | .id'; }
await() { # await <id> <state>
  local s
  for _ in $(seq 150); do s="$(state "$1")"; [ "$s" = "$2" ] && return 0; /bin/sleep 0.2; done
  echo "instance $1 is $s, not $2" >&2; return 1
}
hold() { flag_create "$FLAG" p1 test-build "promote-drain test"; }
# announced_first: a first promotion's pause, as the owner reruns it with
# --announced after the first run wrote the announcement (decision 0079).
announced_first() {
  run pause_running first
  [ "$status" -ne 0 ] && [[ "$output" == *"--announced"* ]]
  PROMOTE_ANNOUNCED=1 pause_running first
}

@test "a later promotion that is not held refuses before any pause" {
  up
  id="$(trigger sleeper)"; await "$id" running
  pause_manifest
  run pause_running later
  [ "$status" -ne 0 ]
  [[ "$output" == *"not held"* ]]
  [ "$(state "$id")" = running ]
  [ "$(journal_get '[.intents[]? | select(.op == "pause")] | length')" = 0 ]
}

@test "a waiting instance paused by a cascade stops for the owner, resuming nothing (decision 0088)" {
  up
  op="$(trigger sleeper)"; await "$op" running
  disposable_api "$D" POST "/api/v1/instances/$op/pause" >/dev/null; await "$op" paused
  p="$(trigger parent)"; await "$p" running
  for _ in $(seq 50); do c="$(child_of "$p")"; [ -n "$c" ] && break; /bin/sleep 0.2; done
  await "$c" waiting
  hold
  pause_manifest
  run pause_running later
  [ "$status" -ne 0 ]
  [[ "$output" == *"stop for the owner"* ]]
  [[ "$output" == *"$c"* ]]
  [ "$(journal_get .phase)" = needs_owner ]
  [ "$(state "$p")" = paused ]
  [ "$(state "$c")" = paused ]
  [ "$(state "$op")" = paused ] # the operator's pause is not ours to resume
  [ "$(journal_get '[.intents[]? | select(.op == "resume")] | length')" = 0 ]
  grep -q -- "- paused by this promotion.*$p" "$PROMOTE_DIR/notify.md"
  [ -f "$FLAG" ]
  grep -q -- "- paused under a root this promotion paused.*$c" "$PROMOTE_DIR/notify.md"
}

@test "a lost pause answer stops for the owner" {
  up
  id="$(trigger sleeper)"; await "$id" running
  hold
  pause_manifest
  # The pause reaches the server, but its answer never arrives.
  srv_req() {
    if [ "$1" = POST ] && [[ "$2" == */pause ]]; then dev_api "$1" "http://127.0.0.1:$SRV_PORT$2" >/dev/null; printf '000 '; return 0; fi
    dev_api "$1" "http://127.0.0.1:$SRV_PORT$2" "${@:3}"
  }
  run pause_running later
  [ "$status" -ne 0 ]
  [[ "$output" == *"stop for the owner"* ]]
  [[ "$output" == *"answer"* ]]
  [ "$(journal_get .phase)" = needs_owner ]
  # The intent was recorded; no 200 answer was.
  [ "$(journal_get "[.intents[] | select(.op == \"pause\" and .instance == \"$id\" and .kind == \"intent\")] | length")" = 1 ]
  [ "$(journal_get "[.intents[] | select(.op == \"pause\" and .instance == \"$id\" and .kind == \"answer\" and .code == 200)] | length")" = 0 ]
}

@test "an operator pause is left alone and listed" {
  up
  op="$(trigger sleeper)"; await "$op" running
  disposable_api "$D" POST "/api/v1/instances/$op/pause" >/dev/null; await "$op" paused
  ours="$(trigger sleeper)"; await "$ours" running
  hold
  pause_manifest
  pause_running later
  await "$ours" paused
  [ "$(state "$op")" = paused ]
  [ "$(journal_get "[.intents[] | select(.instance == \"$op\")] | length")" = 0 ]
  [ "$(journal_get '.operator_paused | join(" ")')" = "$op" ]
  grep -q "$op" "$PROMOTE_DIR/notify.md"
}

@test "a pause refused because the instance already ended is recorded, not stopped for" {
  up
  id="$(trigger quick)"; await "$id" completed
  hold
  pause_manifest
  pause_one "$id" # the sweep saw it running; it ended before the pause
  [ "$(journal_get '.phase')" != needs_owner ]
  [ "$(journal_get "[.ended_before_pause[]? | select(. == \"$id\")] | length")" = 1 ]
  [ "$(journal_get "[.owned[] | select(.id == \"$id\")] | length")" = 0 ]
}

@test "a pause refused while the instance still runs stops for the owner" {
  up
  id="$(trigger sleeper)"; await "$id" running
  hold
  pause_manifest
  srv_req() {
    if [ "$1" = POST ] && [[ "$2" == */pause ]]; then printf '409 {"error":"refused"}'; return 0; fi
    dev_api "$1" "http://127.0.0.1:$SRV_PORT$2" "${@:3}"
  }
  run pause_one "$id"
  [ "$status" -ne 0 ]
  [[ "$output" == *"stop for the owner"* ]]
}

@test "two sweeps less than 10 s apart do not count" {
  up
  hold
  pause_manifest
  pause_running later
  sleep() { :; } # a sleep that returns at once never stands in for the gap
  export PROMOTE_DRAIN_TIMEOUT=40
  t0="$(date +%s)"
  drain later
  [ $(( $(date +%s) - t0 )) -ge 10 ]
  [ "$(journal_get '.drain.clean_at[1] - .drain.clean_at[0] >= 10')" = true ]
}

@test "a drain timeout leaves everything paused and the flag in place" {
  up
  id="$(trigger sleeper)"; await "$id" running
  hold
  pause_manifest
  pause_running later
  export PROMOTE_DRAIN_TIMEOUT=3
  run drain later # the paused script's process is still the server's child
  [ "$status" -ne 0 ]
  [[ "$output" == *"did not drain"* ]]
  [ "$(state "$id")" = paused ]
  [ -f "$FLAG" ]
  [ "$(journal_get .phase)" = needs_owner ]
}

@test "the first promotion drains with configured: false, and its timeout report says admission was not fenced" {
  DISPOSABLE_HOLDFLAG="" up
  id="$(trigger sleeper)"; await "$id" running
  pause_manifest
  announced_first
  export PROMOTE_DRAIN_TIMEOUT=3
  run drain first
  [ "$status" -ne 0 ]
  [[ "$output" == *"admission was not fenced"* ]]
  [ "$(state "$id")" = paused ]
  grep -q 'unheld' "$PROMOTE_DIR/notify.md" # the first promotion's announcement
}

@test "an instance that starts running during the drain is paused by the 5 s sweep" {
  DISPOSABLE_HOLDFLAG="" up
  pause_manifest
  announced_first
  ( rc=0; (drain first) > "$BATS_TEST_TMPDIR/drain.out" 2>&1 || rc=$?; echo "$rc" > "$BATS_TEST_TMPDIR/drain.rc" ) &
  /bin/sleep 1
  late="$(trigger brief)"
  for _ in $(seq 600); do [ -s "$BATS_TEST_TMPDIR/drain.rc" ] && break; /bin/sleep 0.2; done
  cat "$BATS_TEST_TMPDIR/drain.out"
  [ "$(cat "$BATS_TEST_TMPDIR/drain.rc")" = 0 ]
  [ "$(state "$late")" = paused ]
  [ "$(journal_get "[.owned[] | select(.id == \"$late\")] | length")" = 1 ]
}

@test "the server's own layout browser does not block the drain (decision 0074)" {
  DISPOSABLE_ENV="" up
  for _ in $(seq 100); do [ -n "$(cat /proc/"$SRV_PID"/task/*/children 2>/dev/null)" ] && break; /bin/sleep 0.2; done
  [ -n "$(cat /proc/"$SRV_PID"/task/*/children)" ] # the arrangement of up's workflows started it
  SRV_BROWSER="$(DISPOSABLE_ENV="" srv_browser)"
  [ -n "$SRV_BROWSER" ]
  hold
  pause_manifest
  pause_running later
  export PROMOTE_DRAIN_TIMEOUT=60
  drain later
}

@test "a child the drain does not recognise as the layout browser blocks it" {
  DISPOSABLE_ENV="" up
  for _ in $(seq 100); do [ -n "$(cat /proc/"$SRV_PID"/task/*/children 2>/dev/null)" ] && break; /bin/sleep 0.2; done
  SRV_BROWSER="" # e.g. a server whose config resolve reports another browser
  hold
  pause_manifest
  pause_running later
  export PROMOTE_DRAIN_TIMEOUT=30 # past the 10 s quiet window, even under load
  run drain later
  [ "$status" -ne 0 ]
  [[ "$output" == *"child processes"* ]]
}

@test "an owned pause whose in-flight last node finishes ends completed, counts as clean and is listed (decision 0082)" {
  up
  _disposable_workflow "$D" last '{"name":"last","description":"promote-drain","author":"promote-drain","inputs":[],"nodes":[{"id":"run","type":"script","entrypoint":true,"label":"Run","config":{"scriptFile":"run.sh","timeoutSeconds":120}}],"edges":[]}' \
    run.sh $'#!/bin/sh\nsleep 4\necho "{}"'
  id="$(trigger last)"; await "$id" running
  hold
  pause_manifest
  pause_running later
  await "$id" completed # a pause does not stop the node in flight
  export PROMOTE_DRAIN_TIMEOUT=60
  drain later
  [ "$(journal_get '.ended_owned | join(" ")')" = "$id" ]
  grep -q "$id" "$PROMOTE_DIR/notify.md"
}

@test "an owned pause someone resumed keeps the drain from coming clean" {
  up
  id="$(trigger sleeper)"; await "$id" running
  hold
  pause_manifest
  pause_running later
  disposable_api "$D" POST "/api/v1/instances/$id/resume" >/dev/null
  export PROMOTE_DRAIN_TIMEOUT=12
  run drain later
  [ "$status" -ne 0 ]
  # The owned-pause rule on its own: a quiet, held report and no children.
  hold_report() { printf '%s' '{"held":true,"configured":true,"walkers":[],"turns":[],"last_instance_update":null,"quiet_seconds":30,"quiet":true}'; }
  mkdir -p "$BATS_TEST_TMPDIR/proc/$SRV_PID/task/1"; : > "$BATS_TEST_TMPDIR/proc/$SRV_PID/task/1/children"
  PROMOTE_PROC="$BATS_TEST_TMPDIR/proc" run drain_clean later
  [ "$status" -ne 0 ]
  [[ "$output" == *"$id is no longer paused"* ]]
}

@test "stopping for the owner does not resume an owned pause that ended" {
  up
  id="$(trigger quick)"
  hold
  journal_set pause "$(jq -cn --arg i "$id" '{owned: [{id: $i, root: true, stamp: "x"}]}')"
  await "$id" completed
  run stop_for_owner "a test"
  [ "$status" -ne 0 ]
  [ "$(journal_get '[.intents[]? | select(.op == "resume")] | length')" = 0 ]
}

@test "a later promotion's drain never comes clean once the hold is gone" {
  up
  hold
  pause_manifest
  pause_running later
  flag_remove_own "$FLAG" p1 # the hold lifted under the drain
  export PROMOTE_DRAIN_TIMEOUT=15
  run drain later
  [ "$status" -ne 0 ]
  [[ "$output" == *"not held"* ]]
}

@test "a drain never comes clean while the server reports a walker, a turn or a recent write" {
  up
  hold
  pause_manifest
  pause_running later
  export PROMOTE_DRAIN_TIMEOUT=12
  for report in \
    '{"held":true,"configured":true,"walkers":[],"turns":[],"last_instance_update":null,"quiet_seconds":3,"quiet":false}' \
    '{"held":true,"configured":true,"walkers":[{"instance_id":"x"}],"turns":[],"last_instance_update":null,"quiet_seconds":30,"quiet":true}' \
    '{"held":true,"configured":true,"walkers":[],"turns":[{"instance_id":"x"}],"last_instance_update":null,"quiet_seconds":30,"quiet":true}'; do
    eval "hold_report() { printf '%s' '$report'; }"
    run drain later
    [ "$status" -ne 0 ]
    [[ "$output" == *"walkers, turns or recent writes"* ]]
  done
}

@test "a first promotion writes its announcement and refuses before any pause until rerun with --announced (decision 0079)" {
  DISPOSABLE_HOLDFLAG="" up
  id="$(trigger sleeper)"; await "$id" running
  pause_manifest
  PROMOTE_ANNOUNCED=0
  run pause_running first
  [ "$status" -ne 0 ]
  [[ "$output" == *"--announced"* ]]
  [[ "$output" == *"$PROMOTE_DIR/notify.md"* ]]
  grep -q 'unheld' "$PROMOTE_DIR/notify.md"
  [ "$(state "$id")" = running ]
  [ "$(journal_get '[.intents[]? | select(.op == "pause")] | length')" = 0 ]
  PROMOTE_ANNOUNCED=1 pause_running first
  await "$id" paused
  [ "$(grep -c 'unheld' "$PROMOTE_DIR/notify.md")" = 1 ] # announced once
}
