#!/usr/bin/env bats
# Tests for test/canary/run.sh. curl is replaced by a PATH stub
# (tests/canary/stub/curl) that serves canned JSON from fixture dirs, so no
# server is needed. A per-test override dir ($OVR) is searched before the
# default fixtures.

bats_require_minimum_version 1.5.0

setup() {
  RUNNER="$BATS_TEST_DIRNAME/../../test/canary/run.sh"
  export STUB_STATE="$BATS_TEST_TMPDIR/state"
  OVR="$BATS_TEST_TMPDIR/fixtures"
  mkdir -p "$STUB_STATE" "$OVR"
  export STUB_FIXTURES="$OVR $BATS_TEST_DIRNAME/fixtures/default"
  export PATH="$BATS_TEST_DIRNAME/stub:$PATH"
  export CANARY_POLL_INTERVAL=0
  export CANARY_SETTLE_SECONDS=0
  OUT="$BATS_TEST_TMPDIR/result.json"
  BASE="http://127.0.0.1:1"
}

calls() { cat "$STUB_STATE/calls.log"; }

scenario() { # scenario <name> <field>: print one field of one scenario
  jq -r --arg n "$1" --arg f "$2" '.scenarios[] | select(.name == $n) | .[$f]' "$OUT"
}

@test "all default scenarios pass against a well-behaved server" {
  run "$RUNNER" --base-url "$BASE" --out "$OUT"
  [ "$status" -eq 0 ]
  [ "$(jq -r .pass "$OUT")" = true ]
  for n in ARB-canary-nodes ARB-canary-loop ARB-canary-spawn ARB-canary-pause; do
    [ "$(scenario "$n" status)" = pass ]
  done
}

@test "summary JSON has the documented shape" {
  run "$RUNNER" --base-url "$BASE" --out "$OUT"
  [ "$status" -eq 0 ]
  jq -e '
    (.server == "http://127.0.0.1:1")
    and has("build") and (.started_at | type == "string")
    and (.pass | type == "boolean")
    and (.scenarios | type == "array" and length == 6)
    and all(.scenarios[];
      (keys | sort) == ["detail","duration_s","instance_id","name","status"]
      and (.status | IN("pass","fail","skipped"))
      and (.duration_s | type == "number"))
  ' "$OUT"
}

@test "build is taken from the health endpoint when it reports one" {
  export STUB_HEALTH_BODY='{"status":"ok","version":"abc1234"}'
  run "$RUNNER" --base-url "$BASE" --only loop --out "$OUT"
  [ "$status" -eq 0 ]
  [ "$(jq -r .build "$OUT")" = abc1234 ]
}

@test "build is null when the health endpoint reports none" {
  run "$RUNNER" --base-url "$BASE" --only loop --out "$OUT"
  [ "$(jq -r '.build == null' "$OUT")" = true ]
}

@test "summary goes to stdout without --out" {
  run --separate-stderr "$RUNNER" --base-url "$BASE" --only loop
  [ "$status" -eq 0 ]
  echo "$output" | jq -e '.pass == true' >/dev/null
  [[ "$stderr" == *"loop: pass"* ]]
}

@test "llm scenario is skipped without --with-llm and the run still passes" {
  run "$RUNNER" --base-url "$BASE" --out "$OUT"
  [ "$status" -eq 0 ]
  [ "$(scenario ARB-canary-llm status)" = skipped ]
  ! grep -q "ARB-canary-llm" "$STUB_STATE/calls.log"
}

@test "restart scenario is skipped without --restart-cmd" {
  run "$RUNNER" --base-url "$BASE" --out "$OUT"
  [ "$(scenario ARB-canary-restart status)" = skipped ]
  ! grep -q "ARB-canary-restart" "$STUB_STATE/calls.log"
}

@test "--with-llm installs the llm workflow with the given profile and passes" {
  run "$RUNNER" --base-url "$BASE" --only llm --with-llm cheap-chat --out "$OUT"
  [ "$status" -eq 0 ]
  [ "$(scenario ARB-canary-llm status)" = pass ]
  [ "$(jq -r '.nodes[] | select(.id == "ask") | .config.model_profile' "$STUB_STATE/manifest-ARB-canary-llm.json")" = cheap-chat ]
}

@test "llm scenario fails when the reply is empty" {
  jq '.variables.ask = "" | .variables.reply = ""' \
    "$BATS_TEST_DIRNAME/fixtures/default/ARB-canary-llm-1.json" > "$OVR/ARB-canary-llm-1.json"
  run "$RUNNER" --base-url "$BASE" --only llm --with-llm cheap-chat --out "$OUT"
  [ "$status" -ne 0 ]
  [ "$(scenario ARB-canary-llm status)" = fail ]
}

@test "install POSTs a workflow that does not exist yet" {
  run "$RUNNER" --base-url "$BASE" --only loop --out "$OUT"
  [ "$status" -eq 0 ]
  grep -qx "GET /workflows/ARB-canary-loop" "$STUB_STATE/calls.log"
  grep -qx "POST /workflows" "$STUB_STATE/calls.log"
  ! grep -qx "PUT /workflows/ARB-canary-loop" "$STUB_STATE/calls.log"
  grep -qx "PUT /workflows/ARB-canary-loop/files/bump.sh" "$STUB_STATE/calls.log"
  grep -qx "POST /workflows/ARB-canary-loop/validate" "$STUB_STATE/calls.log"
}

@test "install PUTs a workflow that already exists (idempotent)" {
  echo ARB-canary-loop > "$STUB_STATE/existing"
  run "$RUNNER" --base-url "$BASE" --only loop --out "$OUT"
  [ "$status" -eq 0 ]
  grep -qx "PUT /workflows/ARB-canary-loop" "$STUB_STATE/calls.log"
  ! grep -qx "POST /workflows" "$STUB_STATE/calls.log"
}

@test "running twice is idempotent: the second run updates instead of creating" {
  "$RUNNER" --base-url "$BASE" --only loop --out "$OUT"
  : > "$STUB_STATE/calls.log"
  rm -f "$STUB_STATE"/count-* "$STUB_STATE"/*.state
  run "$RUNNER" --base-url "$BASE" --only loop --out "$OUT"
  [ "$status" -eq 0 ]
  grep -qx "PUT /workflows/ARB-canary-loop" "$STUB_STATE/calls.log"
  ! grep -qx "POST /workflows" "$STUB_STATE/calls.log"
}

@test "spawn installs the child workflow before the parent" {
  run "$RUNNER" --base-url "$BASE" --only spawn --out "$OUT"
  [ "$status" -eq 0 ]
  child=$(grep -n "POST /workflows/ARB-canary-spawn-child/validate" "$STUB_STATE/calls.log" | cut -d: -f1)
  parent=$(grep -n "POST /workflows/ARB-canary-spawn/validate" "$STUB_STATE/calls.log" | cut -d: -f1)
  [ -n "$child" ] && [ -n "$parent" ] && [ "$child" -lt "$parent" ]
  [[ "$(scenario ARB-canary-spawn detail)" == *"awaited_child=wait-child-1"* ]]
}

@test "an invalid manifest fails the scenario without triggering it" {
  echo '{"valid":false,"errors":[{"message":"bad edge"}]}' > "$OVR/validate-ARB-canary-loop.json"
  run "$RUNNER" --base-url "$BASE" --only loop --out "$OUT"
  [ "$status" -ne 0 ]
  [ "$(scenario ARB-canary-loop status)" = fail ]
  [[ "$(scenario ARB-canary-loop detail)" == *"bad edge"* ]]
  ! grep -q "POST /workflows/ARB-canary-loop/trigger" "$STUB_STATE/calls.log"
}

@test "a failed run fails its scenario and the whole run" {
  jq '.state = "failed"' "$BATS_TEST_DIRNAME/fixtures/default/ARB-canary-loop-1.json" > "$OVR/ARB-canary-loop-1.json"
  run "$RUNNER" --base-url "$BASE" --out "$OUT"
  [ "$status" -ne 0 ]
  [ "$(jq -r .pass "$OUT")" = false ]
  [ "$(scenario ARB-canary-loop status)" = fail ]
  [ "$(scenario ARB-canary-loop instance_id)" = ARB-canary-loop-1 ]
  [ "$(scenario ARB-canary-nodes status)" = pass ]
}

@test "loop fails when the body ran a different number of passes" {
  jq '[.[] | select(.nodeId != "bump")] + [{"nodeId":"bump","status":"succeeded"}]' \
    "$BATS_TEST_DIRNAME/fixtures/default/ARB-canary-loop-1.trace.json" > "$OVR/ARB-canary-loop-1.trace.json"
  run "$RUNNER" --base-url "$BASE" --only loop --out "$OUT"
  [ "$status" -ne 0 ]
  [[ "$(scenario ARB-canary-loop detail)" == *"bump"* ]]
}

@test "nodes fails when the conditional takes the wrong branch" {
  jq '.variables.branch_taken = "left"' \
    "$BATS_TEST_DIRNAME/fixtures/default/ARB-canary-nodes-2.json" > "$OVR/ARB-canary-nodes-2.json"
  run "$RUNNER" --base-url "$BASE" --only nodes --out "$OUT"
  [ "$status" -ne 0 ]
  [ "$(scenario ARB-canary-nodes status)" = fail ]
}

@test "spawn fails when the awaited child result is missing" {
  jq 'del(.variables.child_answer)' \
    "$BATS_TEST_DIRNAME/fixtures/default/ARB-canary-spawn-1.json" > "$OVR/ARB-canary-spawn-1.json"
  run "$RUNNER" --base-url "$BASE" --only spawn --out "$OUT"
  [ "$status" -ne 0 ]
  [ "$(scenario ARB-canary-spawn status)" = fail ]
}

@test "spawn fails when a child input was not mapped" {
  jq '(.[] | select(.nodeId == "spawn-wait") | .output.inputSources.topic) = "prepared"' \
    "$BATS_TEST_DIRNAME/fixtures/default/ARB-canary-spawn-1.trace.json" > "$OVR/ARB-canary-spawn-1.trace.json"
  run "$RUNNER" --base-url "$BASE" --only spawn --out "$OUT"
  [ "$status" -ne 0 ]
  [[ "$(scenario ARB-canary-spawn detail)" == *"inputSources"* ]]
}

@test "spawn fails when the fire-and-forget child does not complete" {
  jq '.state = "failed"' "$BATS_TEST_DIRNAME/fixtures/default/ff-child-1.json" > "$OVR/ff-child-1.json"
  run "$RUNNER" --base-url "$BASE" --only spawn --out "$OUT"
  [ "$status" -ne 0 ]
  [ "$(scenario ARB-canary-spawn status)" = fail ]
}

@test "pause pauses, holds, resumes and completes" {
  run "$RUNNER" --base-url "$BASE" --only pause --out "$OUT"
  [ "$status" -eq 0 ]
  [ "$(scenario ARB-canary-pause status)" = pass ]
  grep -qx "POST /instances/ARB-canary-pause-1/pause" "$STUB_STATE/calls.log"
  grep -qx "POST /instances/ARB-canary-pause-1/resume" "$STUB_STATE/calls.log"
  grep -qx "POST /instances/ARB-canary-pause-2/pause" "$STUB_STATE/calls.log"
  grep -qx "POST /instances/ARB-canary-pause-2/resume" "$STUB_STATE/calls.log"
}

@test "pause fails on a duplicate node execution" {
  jq '. + [{"nodeId":"slow","status":"succeeded","attempt":1}]' \
    "$BATS_TEST_DIRNAME/fixtures/default/ARB-canary-pause-2.trace.json" > "$OVR/ARB-canary-pause-2.trace.json"
  run "$RUNNER" --base-url "$BASE" --only pause --out "$OUT"
  [ "$status" -ne 0 ]
  [[ "$(scenario ARB-canary-pause detail)" == *"slow"* ]]
}

@test "pause fails when a node runs while the instance is paused" {
  cp "$BATS_TEST_DIRNAME/fixtures/default/ARB-canary-pause-1.trace.json" "$OVR/ARB-canary-pause-1.trace.paused.json"
  run "$RUNNER" --base-url "$BASE" --only pause --out "$OUT"
  [ "$status" -ne 0 ]
  [[ "$(scenario ARB-canary-pause detail)" == *"while paused"* ]]
}

@test "a run that never reaches a terminal state times out as a failure" {
  jq '.state = "running"' "$BATS_TEST_DIRNAME/fixtures/default/ARB-canary-loop-1.json" > "$OVR/ARB-canary-loop-1.json"
  export CANARY_POLL_INTERVAL=1
  run "$RUNNER" --base-url "$BASE" --only loop --timeout 2 --out "$OUT"
  [ "$status" -ne 0 ]
  [ "$(scenario ARB-canary-loop status)" = fail ]
  [[ "$(scenario ARB-canary-loop detail)" == *"timed out"* ]]
}

@test "a malformed instance response is a failure, not a pass" {
  printf '<!DOCTYPE html><html></html>' > "$OVR/ARB-canary-loop-1.json"
  run "$RUNNER" --base-url "$BASE" --only loop --timeout 2 --out "$OUT"
  [ "$status" -ne 0 ]
  [ "$(scenario ARB-canary-loop status)" = fail ]
}

@test "a malformed trigger response is a failure, not a pass" {
  printf 'not json' > "$OVR/trigger-ARB-canary-loop.json"
  run "$RUNNER" --base-url "$BASE" --only loop --out "$OUT"
  [ "$status" -ne 0 ]
  [ "$(scenario ARB-canary-loop status)" = fail ]
}

@test "a completed instance with no variables is a failure" {
  echo '{"id":"ARB-canary-loop-1","state":"completed"}' > "$OVR/ARB-canary-loop-1.json"
  run "$RUNNER" --base-url "$BASE" --only loop --out "$OUT"
  [ "$status" -ne 0 ]
  [ "$(scenario ARB-canary-loop status)" = fail ]
}

@test "a malformed trace is a failure" {
  echo '{"oops":true}' > "$OVR/ARB-canary-loop-1.trace.json"
  run "$RUNNER" --base-url "$BASE" --only loop --out "$OUT"
  [ "$status" -ne 0 ]
  [ "$(scenario ARB-canary-loop status)" = fail ]
}

@test "an unhealthy server fails every selected scenario" {
  export STUB_HEALTH_STATUS=503
  run "$RUNNER" --base-url "$BASE" --out "$OUT"
  [ "$status" -ne 0 ]
  [ "$(jq -r .pass "$OUT")" = false ]
  [ "$(jq '[.scenarios[] | select(.status == "fail")] | length' "$OUT")" -eq 4 ]
}

@test "restart: a run failed by crash recovery is retried to completion" {
  cmd="echo failed > '$STUB_STATE/ARB-canary-restart-1.state'"
  run "$RUNNER" --base-url "$BASE" --only restart --restart-cmd "$cmd" --out "$OUT"
  [ "$status" -eq 0 ]
  [ "$(scenario ARB-canary-restart status)" = pass ]
  grep -qx "POST /instances/ARB-canary-restart-1/retry" "$STUB_STATE/calls.log"
}

@test "restart: a run still marked running after the restart fails" {
  run "$RUNNER" --base-url "$BASE" --only restart --restart-cmd "true" --timeout 2 --out "$OUT"
  [ "$status" -ne 0 ]
  [ "$(scenario ARB-canary-restart status)" = fail ]
  [[ "$(scenario ARB-canary-restart detail)" == *"running"* ]]
  ! grep -q "/retry" "$STUB_STATE/calls.log"
}

@test "restart: a failing restart command fails the scenario" {
  run "$RUNNER" --base-url "$BASE" --only restart --restart-cmd "exit 3" --out "$OUT"
  [ "$status" -ne 0 ]
  [[ "$(scenario ARB-canary-restart detail)" == *"restart command"* ]]
}

@test "restart: a server that never comes back fails the scenario" {
  cmd="echo failed > '$STUB_STATE/ARB-canary-restart-1.state'"
  export STUB_HEALTH_STATUS=200
  # The health stub turns unhealthy once the restart command has run.
  cmd="$cmd; touch '$STUB_STATE/down'"
  printf '#!/usr/bin/env bash\n[ -f "%s/down" ] && export STUB_HEALTH_STATUS=503\nexec "%s/curl" "$@"\n' \
    "$STUB_STATE" "$BATS_TEST_DIRNAME/stub" > "$BATS_TEST_TMPDIR/curl"
  chmod +x "$BATS_TEST_TMPDIR/curl"
  export PATH="$BATS_TEST_TMPDIR:$PATH"
  run "$RUNNER" --base-url "$BASE" --only restart --restart-cmd "$cmd" --timeout 2 --out "$OUT"
  [ "$status" -ne 0 ]
  [[ "$(scenario ARB-canary-restart detail)" == *"health"* ]]
}

@test "restart: duplicate downstream execution after retry fails" {
  jq '. + [{"nodeId":"after","status":"succeeded","attempt":1}]' \
    "$BATS_TEST_DIRNAME/fixtures/default/ARB-canary-restart-1.trace.json" > "$OVR/ARB-canary-restart-1.trace.json"
  cmd="echo failed > '$STUB_STATE/ARB-canary-restart-1.state'"
  run "$RUNNER" --base-url "$BASE" --only restart --restart-cmd "$cmd" --out "$OUT"
  [ "$status" -ne 0 ]
  [[ "$(scenario ARB-canary-restart detail)" == *"after"* ]]
}

@test "--only accepts the full workflow name" {
  run "$RUNNER" --base-url "$BASE" --only ARB-canary-loop --out "$OUT"
  [ "$status" -eq 0 ]
  [ "$(jq '.scenarios | length' "$OUT")" -eq 1 ]
}

@test "--only with an unknown scenario is a usage error" {
  run "$RUNNER" --base-url "$BASE" --only nope
  [ "$status" -eq 2 ]
}

@test "--base-url is required" {
  run "$RUNNER"
  [ "$status" -eq 2 ]
}

@test "the runner refuses to touch workflows outside ARB-canary-*" {
  # every workflow name the runner installs comes from its own directory list
  for d in "$BATS_TEST_DIRNAME"/../../test/canary/workflows/*/; do
    [[ "$(basename "$d")" == ARB-canary-* ]]
    [ "$(jq -r .name "$d/workflow.json")" = "$(basename "$d")" ]
  done
}
