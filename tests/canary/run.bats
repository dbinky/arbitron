#!/usr/bin/env bats
# Tests for test/canary/run.sh. curl is replaced by a PATH stub
# (tests/canary/stub/curl) that serves canned JSON from fixture dirs, so no
# server is needed. A per-test override dir ($OVR) is searched before the
# default fixtures.

bats_require_minimum_version 1.5.0

setup() {
  RUNNER="$BATS_TEST_DIRNAME/../../test/canary/run.sh"
  DEF="$BATS_TEST_DIRNAME/fixtures/default"
  export STUB_STATE="$BATS_TEST_TMPDIR/state"
  OVR="$BATS_TEST_TMPDIR/fixtures"
  mkdir -p "$STUB_STATE" "$OVR"
  export STUB_FIXTURES="$OVR $DEF"
  export PATH="$BATS_TEST_DIRNAME/stub:$PATH"
  export CANARY_POLL_INTERVAL=0
  export CANARY_SETTLE_SECONDS=0
  export CANARY_HOLD_SECONDS=0
  export CANARY_RESTART_SETTLE_SECONDS=0
  export CANARY_LOCK_FILE="$BATS_TEST_TMPDIR/canary.lock"
  OUT="$BATS_TEST_TMPDIR/result.json"
  BASE="http://127.0.0.1:1"
  UUID_RE='^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'
  # Server pids for the restart protocol: DEAD has exited, LIVE is running.
  sleep 0 & DEAD=$!; wait "$DEAD"
  sleep 300 >/dev/null 2>&1 3>&- &
  LIVE=$!
  # The stub ss reports STUB_STATE/listener.pid as the process serving the
  # base URL: DEAD before the restart, LIVE after it.
  echo "$DEAD" > "$STUB_STATE/listener.pid"
  NEW_LISTENER="echo $LIVE > '$STUB_STATE/listener.pid'"
  PIDS="$NEW_LISTENER; echo ARB_CANARY_OLD_PID=$DEAD; echo ARB_CANARY_NEW_PID=$LIVE"
  FAIL_RUN="echo failed > '$STUB_STATE/ARB-canary-restart-1.state'"
}

teardown() {
  kill "$LIVE" 2>/dev/null || true
  if [ -f "$BATS_TEST_TMPDIR/child.pid" ]; then kill "$(cat "$BATS_TEST_TMPDIR/child.pid")" 2>/dev/null || true; fi
}

scenario() { # scenario <name> <field>: print one field of one scenario
  jq -r --arg n "$1" --arg f "$2" '.scenarios[] | select(.name == $n) | .[$f]' "$OUT"
}

called() { grep -qx "$1" "$STUB_STATE/calls.log"; }
line_of() { grep -nx "$1" "$STUB_STATE/calls.log" | head -1 | cut -d: -f1; }
gate_of() { jq -r ".variables.$2" "$STUB_STATE/trigger-$1.json"; }
no_instance_mutations() { ! grep -qE '^POST /instances/' "$STUB_STATE/calls.log"; }

restart_run() { # restart_run [extra args...]: run the restart scenario
  run "$RUNNER" --base-url "$BASE" --only restart --isolated-server \
    --restart-cmd "${RESTART_CMD:-$FAIL_RUN; $PIDS}" --out "$OUT" "$@"
}

# ------------------------------------------------------------- general ---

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

@test "every bundled workflow is named ARB-canary-* after its folder" {
  for d in "$BATS_TEST_DIRNAME"/../../test/canary/workflows/*/; do
    [[ "$(basename "$d")" == ARB-canary-* ]]
    [[ "$(basename "$d")" != ARB-canary-ns-* ]] # reserved for --namespace
    [ "$(jq -r .name "$d/workflow.json")" = "$(basename "$d")" ]
  done
}

# -------------------------------------------------- shell failure paths ---

@test "an --out path that cannot be written fails the run" {
  run "$RUNNER" --base-url "$BASE" --only loop --out "$BATS_TEST_TMPDIR/missing-dir/result.json"
  [ "$status" -ne 0 ]
  [[ "$output" == *"cannot write"* ]]
}

@test "a summary that cannot be generated fails the run" {
  mkdir -p "$BATS_TEST_TMPDIR/jqwrap"
  real_jq="$(command -v jq)"
  printf '#!/usr/bin/env bash\nfor a in "$@"; do [ "$a" = -s ] && exit 5; done\nexec "%s" "$@"\n' "$real_jq" \
    > "$BATS_TEST_TMPDIR/jqwrap/jq"
  chmod +x "$BATS_TEST_TMPDIR/jqwrap/jq"
  PATH="$BATS_TEST_TMPDIR/jqwrap:$PATH" run "$RUNNER" --base-url "$BASE" --only loop --out "$OUT"
  [ "$status" -ne 0 ]
}

@test "a lost scenario record fails the run" {
  mkdir -p "$BATS_TEST_TMPDIR/jqwrap"
  real_jq="$(command -v jq)"
  printf '#!/usr/bin/env bash\nfor a in "$@"; do [ "$a" = -nc ] && exit 5; done\nexec "%s" "$@"\n' "$real_jq" \
    > "$BATS_TEST_TMPDIR/jqwrap/jq"
  chmod +x "$BATS_TEST_TMPDIR/jqwrap/jq"
  PATH="$BATS_TEST_TMPDIR/jqwrap:$PATH" run "$RUNNER" --base-url "$BASE" --only loop --out "$OUT"
  [ "$status" -ne 0 ]
}

# ----------------------------------------------------------- locking ---

@test "a second concurrent run waits for the lock and gives up at the timeout" {
  command -v flock >/dev/null || skip "flock not installed"
  flock "$CANARY_LOCK_FILE" sleep 5 &
  holder=$!
  sleep 0.5
  run "$RUNNER" --base-url "$BASE" --only loop --timeout 1 --out "$OUT"
  kill "$holder" 2>/dev/null || true
  [ "$status" -ne 0 ]
  [[ "$output" == *"lock"* ]]
  [ ! -s "$STUB_STATE/calls.log" ]
}

@test "--lock-file overrides the lock path" {
  run "$RUNNER" --base-url "$BASE" --only loop --lock-file "$BATS_TEST_TMPDIR/other.lock" --out "$OUT"
  [ "$status" -eq 0 ]
  [ -e "$BATS_TEST_TMPDIR/other.lock" ]
}

# ------------------------------------------------------------- install ---

@test "install POSTs a workflow that does not exist yet" {
  run "$RUNNER" --base-url "$BASE" --only loop --out "$OUT"
  [ "$status" -eq 0 ]
  called "GET /workflows/ARB-canary-loop"
  called "POST /workflows"
  ! called "PUT /workflows/ARB-canary-loop" || false
  called "PUT /workflows/ARB-canary-loop/files/bump.sh"
  called "POST /workflows/ARB-canary-loop/validate"
}

@test "install PUTs a workflow that already exists (idempotent)" {
  echo ARB-canary-loop > "$STUB_STATE/existing"
  run "$RUNNER" --base-url "$BASE" --only loop --out "$OUT"
  [ "$status" -eq 0 ]
  called "PUT /workflows/ARB-canary-loop"
  ! called "POST /workflows"
}

@test "install falls back to PUT when a concurrent create wins (409)" {
  echo 409 > "$OVR/create-status-ARB-canary-loop"
  echo '{"error":"exists","code":"CONFLICT"}' > "$OVR/create-ARB-canary-loop.json"
  run "$RUNNER" --base-url "$BASE" --only loop --out "$OUT"
  [ "$status" -eq 0 ]
  called "POST /workflows"
  called "PUT /workflows/ARB-canary-loop"
}

@test "a create response naming another workflow fails with zero further mutations" {
  echo '{"name":"someone-elses-workflow"}' > "$OVR/create-ARB-canary-loop.json"
  run "$RUNNER" --base-url "$BASE" --only loop --out "$OUT"
  [ "$status" -ne 0 ]
  [[ "$(scenario ARB-canary-loop detail)" == *"someone-elses-workflow"* ]]
  ! grep -q "/files/" "$STUB_STATE/calls.log" || false
  ! grep -q "/trigger" "$STUB_STATE/calls.log"
}

@test "an update response naming another workflow fails" {
  echo ARB-canary-loop > "$STUB_STATE/existing"
  echo '{"name":"someone-elses-workflow"}' > "$OVR/update-ARB-canary-loop.json"
  run "$RUNNER" --base-url "$BASE" --only loop --out "$OUT"
  [ "$status" -ne 0 ]
  ! grep -q "/trigger" "$STUB_STATE/calls.log"
}

@test "running twice is idempotent: the second run updates instead of creating" {
  "$RUNNER" --base-url "$BASE" --only loop --out "$OUT"
  : > "$STUB_STATE/calls.log"
  rm -f "$STUB_STATE"/count-* "$STUB_STATE"/*.state "$STUB_STATE/ids"
  run "$RUNNER" --base-url "$BASE" --only loop --out "$OUT"
  [ "$status" -eq 0 ]
  called "PUT /workflows/ARB-canary-loop"
  ! called "POST /workflows"
}

@test "an invalid manifest fails the scenario without triggering it" {
  echo '{"valid":false,"errors":[{"message":"bad edge"}]}' > "$OVR/validate-ARB-canary-loop.json"
  run "$RUNNER" --base-url "$BASE" --only loop --out "$OUT"
  [ "$status" -ne 0 ]
  [ "$(scenario ARB-canary-loop status)" = fail ]
  [[ "$(scenario ARB-canary-loop detail)" == *"bad edge"* ]]
  ! grep -q "POST /workflows/ARB-canary-loop/trigger" "$STUB_STATE/calls.log"
}

# --------------------------------------------------- run outcomes ---

@test "a failed run fails its scenario and the whole run" {
  jq '.state = "failed"' "$DEF/ARB-canary-loop-1.json" > "$OVR/ARB-canary-loop-1.json"
  run "$RUNNER" --base-url "$BASE" --out "$OUT"
  [ "$status" -ne 0 ]
  [ "$(jq -r .pass "$OUT")" = false ]
  [ "$(scenario ARB-canary-loop status)" = fail ]
  [[ "$(scenario ARB-canary-loop instance_id)" =~ $UUID_RE ]]
  [ "$(scenario ARB-canary-nodes status)" = pass ]
}

@test "loop fails when the body ran a different number of passes" {
  jq '[.[] | select(.nodeId != "bump")] + [{"nodeId":"bump","status":"succeeded"}]' \
    "$DEF/ARB-canary-loop-1.trace.json" > "$OVR/ARB-canary-loop-1.trace.json"
  run "$RUNNER" --base-url "$BASE" --only loop --out "$OUT"
  [ "$status" -ne 0 ]
  [[ "$(scenario ARB-canary-loop detail)" == *"bump"* ]]
}

@test "nodes fails when the conditional takes the wrong branch" {
  jq '.variables.branch_taken = "left"' "$DEF/ARB-canary-nodes-2.json" > "$OVR/ARB-canary-nodes-2.json"
  run "$RUNNER" --base-url "$BASE" --only nodes --out "$OUT"
  [ "$status" -ne 0 ]
  [ "$(scenario ARB-canary-nodes status)" = fail ]
}

@test "a run that never reaches a terminal state times out as a failure" {
  jq '.state = "running"' "$DEF/ARB-canary-loop-1.json" > "$OVR/ARB-canary-loop-1.json"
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
  echo '{"workflowName":"ARB-canary-loop","state":"completed"}' > "$OVR/ARB-canary-loop-1.json"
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

# ------------------------------------------- instance identity checks ---

@test "a trigger id that is not a UUID fails with zero instance mutations" {
  echo '{"instanceId":"../workflows/x","state":"running"}' > "$OVR/trigger-ARB-canary-pause.json"
  run "$RUNNER" --base-url "$BASE" --only pause --out "$OUT"
  [ "$status" -ne 0 ]
  [[ "$(scenario ARB-canary-pause detail)" == *"UUID"* ]]
  no_instance_mutations
  ! grep -q "/files/gates/" "$STUB_STATE/calls.log"
}

@test "an instance of another workflow is never paused" {
  jq '.workflowName = "someone-elses-workflow"' "$DEF/ARB-canary-pause-1.json" > "$OVR/ARB-canary-pause-1.json"
  run "$RUNNER" --base-url "$BASE" --only pause --out "$OUT"
  [ "$status" -ne 0 ]
  no_instance_mutations
}

@test "an instance whose fetched id differs is never paused" {
  jq '.id = "33333333-3333-4333-8333-333333333333"' "$DEF/ARB-canary-pause-1.json" > "$OVR/ARB-canary-pause-1.json"
  run "$RUNNER" --base-url "$BASE" --only pause --out "$OUT"
  [ "$status" -ne 0 ]
  no_instance_mutations
}

@test "an instance of another workflow is never retried after a restart" {
  jq '.workflowName = "someone-elses-workflow"' "$DEF/ARB-canary-restart-1.json" > "$OVR/ARB-canary-restart-1.json"
  restart_run
  [ "$status" -ne 0 ]
  no_instance_mutations
}

# --------------------------------------------------------------- llm ---

@test "llm scenario is skipped without --with-llm and the run still passes" {
  run "$RUNNER" --base-url "$BASE" --out "$OUT"
  [ "$status" -eq 0 ]
  [ "$(scenario ARB-canary-llm status)" = skipped ]
  ! grep -q "ARB-canary-llm" "$STUB_STATE/calls.log"
}

@test "--with-llm installs the llm workflow with the given profile and passes" {
  run "$RUNNER" --base-url "$BASE" --only llm --with-llm cheap-chat --out "$OUT"
  [ "$status" -eq 0 ]
  [ "$(scenario ARB-canary-llm status)" = pass ]
  [ "$(jq -r '.nodes[] | select(.id == "ask") | .config.model_profile' "$STUB_STATE/manifest-ARB-canary-llm.json")" = cheap-chat ]
}

@test "llm scenario fails when the response text is empty" {
  jq '.variables.ask = {"response": ""} | .variables.reply = ""' "$DEF/ARB-canary-llm-1.json" > "$OVR/ARB-canary-llm-1.json"
  run "$RUNNER" --base-url "$BASE" --only llm --with-llm cheap-chat --out "$OUT"
  [ "$status" -ne 0 ]
  [ "$(scenario ARB-canary-llm status)" = fail ]
}

@test "llm scenario fails when the response lacks the token" {
  jq '.variables.ask = {"response": "Sure! Here you go."}' "$DEF/ARB-canary-llm-1.json" > "$OVR/ARB-canary-llm-1.json"
  run "$RUNNER" --base-url "$BASE" --only llm --with-llm cheap-chat --out "$OUT"
  [ "$status" -ne 0 ]
  [[ "$(scenario ARB-canary-llm detail)" == *"CANARY-ACK-4729"* ]]
}

@test "llm scenario fails when the output is not the wrapped response shape" {
  jq '.variables.ask = {"other": "CANARY-ACK-4729"}' "$DEF/ARB-canary-llm-1.json" > "$OVR/ARB-canary-llm-1.json"
  run "$RUNNER" --base-url "$BASE" --only llm --with-llm cheap-chat --out "$OUT"
  [ "$status" -ne 0 ]
}

# ------------------------------------------------------------- spawn ---

@test "spawn installs the child workflow before the parent and passes" {
  run "$RUNNER" --base-url "$BASE" --only spawn --out "$OUT"
  [ "$status" -eq 0 ]
  child=$(line_of "POST /workflows/ARB-canary-spawn-child/validate")
  parent=$(line_of "POST /workflows/ARB-canary-spawn/validate")
  [ -n "$child" ] && [ -n "$parent" ] && [ "$child" -lt "$parent" ]
  [[ "$(scenario ARB-canary-spawn detail)" == *"awaited_child=22222222-2222-4222-8222-222222222222"* ]]
}

@test "spawn releases the fire-and-forget child only after the parent completed" {
  run "$RUNNER" --base-url "$BASE" --only spawn --out "$OUT"
  [ "$status" -eq 0 ]
  tok="$(gate_of ARB-canary-spawn-1 ff_gate)"
  [ "$(line_of "PUT /workflows/ARB-canary-spawn-child/files/gates/$tok")" -gt 0 ]
}

@test "spawn fails when the fire-and-forget child already finished with the parent" {
  jq 'del(._held)' "$DEF/11111111-1111-4111-8111-111111111111.json" > "$OVR/11111111-1111-4111-8111-111111111111.json"
  run "$RUNNER" --base-url "$BASE" --only spawn --out "$OUT"
  [ "$status" -ne 0 ]
  [[ "$(scenario ARB-canary-spawn detail)" == *"fire_and_forget child"* ]]
}

@test "spawn fails when the awaited child result is missing" {
  jq 'del(.variables.child_answer)' "$DEF/ARB-canary-spawn-1.json" > "$OVR/ARB-canary-spawn-1.json"
  run "$RUNNER" --base-url "$BASE" --only spawn --out "$OUT"
  [ "$status" -ne 0 ]
  [ "$(scenario ARB-canary-spawn status)" = fail ]
}

@test "spawn fails when the awaited child id is missing" {
  jq 'del(.variables["spawn-wait"].childInstanceId)' "$DEF/ARB-canary-spawn-1.json" > "$OVR/ARB-canary-spawn-1.json"
  run "$RUNNER" --base-url "$BASE" --only spawn --out "$OUT"
  [ "$status" -ne 0 ]
}

@test "spawn fails when both modes report the same child" {
  jq '.variables["spawn-wait"].childInstanceId = .variables["spawn-ff"].childInstanceId' \
    "$DEF/ARB-canary-spawn-1.json" > "$OVR/ARB-canary-spawn-1.json"
  run "$RUNNER" --base-url "$BASE" --only spawn --out "$OUT"
  [ "$status" -ne 0 ]
  [[ "$(scenario ARB-canary-spawn detail)" == *"distinct"* ]]
}

@test "spawn fails when a child runs another workflow" {
  jq '.workflowName = "someone-elses-workflow"' "$DEF/22222222-2222-4222-8222-222222222222.json" \
    > "$OVR/22222222-2222-4222-8222-222222222222.json"
  run "$RUNNER" --base-url "$BASE" --only spawn --out "$OUT"
  [ "$status" -ne 0 ]
}

@test "spawn fails when an awaited input was not mapped" {
  jq '(.[] | select(.nodeId == "spawn-wait") | .output.inputSources.topic) = "prepared"' \
    "$DEF/ARB-canary-spawn-1.trace.json" > "$OVR/ARB-canary-spawn-1.trace.json"
  run "$RUNNER" --base-url "$BASE" --only spawn --out "$OUT"
  [ "$status" -ne 0 ]
  [[ "$(scenario ARB-canary-spawn detail)" == *"inputSources"* ]]
}

@test "spawn fails when inputSources carries an unexpected extra input" {
  jq '.variables["spawn-ff"].inputSources.extra = "prepared"' "$DEF/ARB-canary-spawn-1.json" > "$OVR/ARB-canary-spawn-1.json"
  run "$RUNNER" --base-url "$BASE" --only spawn --out "$OUT"
  [ "$status" -ne 0 ]
  [[ "$(scenario ARB-canary-spawn detail)" == *"inputSources"* ]]
}

@test "spawn fails when the fire-and-forget child does not complete" {
  jq '.state = "failed" | del(._held)' "$DEF/11111111-1111-4111-8111-111111111111.json" \
    > "$OVR/11111111-1111-4111-8111-111111111111.json"
  run "$RUNNER" --base-url "$BASE" --only spawn --out "$OUT"
  [ "$status" -ne 0 ]
  [ "$(scenario ARB-canary-spawn status)" = fail ]
}

# ------------------------------------------------------------- pause ---

@test "pause pauses, holds, resumes and completes both runs" {
  run "$RUNNER" --base-url "$BASE" --only pause --out "$OUT"
  [ "$status" -eq 0 ]
  [ "$(scenario ARB-canary-pause status)" = pass ]
  called "POST /instances/ARB-canary-pause-1/pause"
  called "POST /instances/ARB-canary-pause-1/resume"
  called "POST /instances/ARB-canary-pause-2/pause"
  called "POST /instances/ARB-canary-pause-2/resume"
}

@test "hold run: the gated step is released only after the pause took effect" {
  run "$RUNNER" --base-url "$BASE" --only pause --out "$OUT"
  [ "$status" -eq 0 ]
  rel="$(line_of "PUT /workflows/ARB-canary-pause/files/gates/$(gate_of ARB-canary-pause-1 gate)")"
  [ "$rel" -gt "$(line_of "POST /instances/ARB-canary-pause-1/pause")" ]
  [ "$rel" -lt "$(line_of "POST /instances/ARB-canary-pause-1/resume")" ]
}

@test "early resume: the gated step is released only after the resume" {
  run "$RUNNER" --base-url "$BASE" --only pause --out "$OUT"
  [ "$status" -eq 0 ]
  rel="$(line_of "PUT /workflows/ARB-canary-pause/files/gates/$(gate_of ARB-canary-pause-2 gate)")"
  [ "$rel" -gt "$(line_of "POST /instances/ARB-canary-pause-2/resume")" ]
}

@test "the audit gate is released last, after the run reached the audit step" {
  run "$RUNNER" --base-url "$BASE" --only pause --out "$OUT"
  [ "$status" -eq 0 ]
  a="$(line_of "PUT /workflows/ARB-canary-pause/files/gates/$(gate_of ARB-canary-pause-2 audit_gate)")"
  g="$(line_of "PUT /workflows/ARB-canary-pause/files/gates/$(gate_of ARB-canary-pause-2 gate)")"
  [ "$a" -gt "$g" ]
}

@test "pause fails when the run crosses the node boundary while paused" {
  export STUB_UNPAUSE_ON_RELEASE=1
  run "$RUNNER" --base-url "$BASE" --only pause --out "$OUT"
  [ "$status" -ne 0 ]
  [[ "$(scenario ARB-canary-pause detail)" == *"left paused"* ]]
}

@test "pause fails when a node runs while the instance is paused" {
  cp "$DEF/ARB-canary-pause-1.trace.json" "$OVR/ARB-canary-pause-1.trace.paused.json"
  run "$RUNNER" --base-url "$BASE" --only pause --out "$OUT"
  [ "$status" -ne 0 ]
  [[ "$(scenario ARB-canary-pause detail)" == *"while paused"* ]]
}

@test "pause fails, without resuming, when the pause does not take effect" {
  export STUB_PAUSE_NOOP=1
  run "$RUNNER" --base-url "$BASE" --only pause --out "$OUT"
  [ "$status" -ne 0 ]
  [[ "$(scenario ARB-canary-pause detail)" == *"not paused"* ]]
  ! grep -q "/resume" "$STUB_STATE/calls.log"
}

@test "pause fails on a duplicate node execution" {
  jq '. + [{"nodeId":"slow","status":"succeeded","attempt":1}]' \
    "$DEF/ARB-canary-pause-2.trace.json" > "$OVR/ARB-canary-pause-2.trace.json"
  run "$RUNNER" --base-url "$BASE" --only pause --out "$OUT"
  [ "$status" -ne 0 ]
  [[ "$(scenario ARB-canary-pause detail)" == *"slow"* ]]
}

@test "pause fails when the audit ledger shows a step ran twice" {
  jq '.variables.ledger = "begin,slow,after,slow,audit"' "$DEF/ARB-canary-pause-2.json" > "$OVR/ARB-canary-pause-2.json"
  run "$RUNNER" --base-url "$BASE" --only pause --out "$OUT"
  [ "$status" -ne 0 ]
  [[ "$(scenario ARB-canary-pause detail)" == *"ledger"* ]]
}

# ----------------------------------------------------------- restart ---

@test "restart scenario is skipped without --restart-cmd" {
  run "$RUNNER" --base-url "$BASE" --out "$OUT"
  [ "$(scenario ARB-canary-restart status)" = skipped ]
  ! grep -q "ARB-canary-restart" "$STUB_STATE/calls.log"
}

@test "--restart-cmd without --isolated-server is refused as a usage error" {
  run "$RUNNER" --base-url "$BASE" --restart-cmd "true" --out "$OUT"
  [ "$status" -eq 2 ]
  [[ "$output" == *"--isolated-server"* ]]
  [ ! -e "$STUB_STATE/calls.log" ]
}

@test "restart: a run failed by crash recovery is retried to completion" {
  restart_run
  [ "$status" -eq 0 ]
  [ "$(scenario ARB-canary-restart status)" = pass ]
  called "POST /instances/ARB-canary-restart-1/retry"
}

@test "restart: the gated step is released only after the retry" {
  restart_run
  [ "$status" -eq 0 ]
  rel="$(line_of "PUT /workflows/ARB-canary-restart/files/gates/$(gate_of ARB-canary-restart-1 gate)")"
  [ "$rel" -gt "$(line_of "POST /instances/ARB-canary-restart-1/retry")" ]
}

@test "restart: refused when other runs are running on the server" {
  marker="$BATS_TEST_TMPDIR/restarted"
  echo '[{"id":"33333333-3333-4333-8333-333333333333"}]' > "$OVR/instances-running.json"
  RESTART_CMD="touch '$marker'" restart_run
  [ "$status" -ne 0 ]
  [[ "$(scenario ARB-canary-restart detail)" == *"not isolated"* ]]
  [ ! -e "$marker" ]
}

@test "restart: the running-instances query includes dismissed runs" {
  restart_run
  [ "$status" -eq 0 ]
  grep -q '^GET /instances?.*state=running.*includeDismissed=true' "$STUB_STATE/calls.log"
}

@test "restart: refused when the running-instances list is empty" {
  marker="$BATS_TEST_TMPDIR/restarted"
  echo '[]' > "$OVR/instances-running.json"
  RESTART_CMD="touch '$marker'" restart_run
  [ "$status" -ne 0 ]
  [[ "$(scenario ARB-canary-restart detail)" == *"not isolated"* ]]
  [ ! -e "$marker" ]
}

@test "restart: refused when a running-instances entry has no id" {
  marker="$BATS_TEST_TMPDIR/restarted"
  echo '[{"state":"running"}]' > "$OVR/instances-running.json"
  RESTART_CMD="touch '$marker'" restart_run
  [ "$status" -ne 0 ]
  [ ! -e "$marker" ]
}

@test "restart: refused when the running-instances list is unreadable" {
  marker="$BATS_TEST_TMPDIR/restarted"
  echo 'oops' > "$OVR/instances-running.json"
  RESTART_CMD="touch '$marker'" restart_run
  [ "$status" -ne 0 ]
  [ ! -e "$marker" ]
}

@test "restart: a run still marked running after the restart fails" {
  RESTART_CMD="$PIDS" restart_run --timeout 2
  [ "$status" -ne 0 ]
  [[ "$(scenario ARB-canary-restart detail)" == *"running"* ]]
  ! grep -q "/retry" "$STUB_STATE/calls.log"
}

@test "restart: a run failed at another node is not crash recovery" {
  jq '.failedNodeId = "begin"' "$DEF/ARB-canary-restart-1.json" > "$OVR/ARB-canary-restart-1.json"
  restart_run
  [ "$status" -ne 0 ]
  [[ "$(scenario ARB-canary-restart detail)" == *"failedNodeId"* ]]
  ! grep -q "/retry" "$STUB_STATE/calls.log"
}

@test "restart: fails when the retry did not rerun the interrupted step" {
  jq '[.[] | select(.nodeId != "slow")]' "$DEF/ARB-canary-restart-1.trace.json" > "$OVR/ARB-canary-restart-1.trace.json"
  restart_run
  [ "$status" -ne 0 ]
  [[ "$(scenario ARB-canary-restart detail)" == *"slow"* ]]
}

@test "restart: an orphaned step that writes late fails the ledger check" {
  jq '.variables.ledger = "begin,slow,after,slow,audit"' "$DEF/ARB-canary-restart-1.json" > "$OVR/ARB-canary-restart-1.json"
  restart_run
  [ "$status" -ne 0 ]
  [[ "$(scenario ARB-canary-restart detail)" == *"ledger"* ]]
}

@test "restart: a failing restart command fails the scenario" {
  RESTART_CMD="exit 3" restart_run
  [ "$status" -ne 0 ]
  [[ "$(scenario ARB-canary-restart detail)" == *"restart command"* ]]
}

@test "restart: a server that never comes back fails the scenario" {
  RESTART_CMD="$FAIL_RUN; $PIDS; touch '$STUB_STATE/down'"
  printf '#!/usr/bin/env bash\n[ -f "%s/down" ] && export STUB_HEALTH_STATUS=503\nexec "%s/curl" "$@"\n' \
    "$STUB_STATE" "$BATS_TEST_DIRNAME/stub" > "$BATS_TEST_TMPDIR/curl"
  chmod +x "$BATS_TEST_TMPDIR/curl"
  export PATH="$BATS_TEST_TMPDIR:$PATH"
  restart_run --timeout 2
  [ "$status" -ne 0 ]
  [[ "$(scenario ARB-canary-restart detail)" == *"health"* ]]
}

# ------------------------------------------------- restart: real restart ---

@test "restart: a command that prints no server pids is not proof of a restart" {
  RESTART_CMD="$FAIL_RUN" restart_run
  [ "$status" -ne 0 ]
  [[ "$(scenario ARB-canary-restart detail)" == *"ARB_CANARY_OLD_PID"* ]]
  ! grep -q "/retry" "$STUB_STATE/calls.log"
}

@test "restart: the old server pid still alive is not a restart" {
  RESTART_CMD="$FAIL_RUN; echo ARB_CANARY_OLD_PID=$LIVE; echo ARB_CANARY_NEW_PID=$LIVE" restart_run
  [ "$status" -ne 0 ]
  ! grep -q "/retry" "$STUB_STATE/calls.log"
}

@test "restart: a new server pid that is not running fails" {
  RESTART_CMD="$FAIL_RUN; echo ARB_CANARY_OLD_PID=$DEAD; echo ARB_CANARY_NEW_PID=$DEAD" restart_run
  [ "$status" -ne 0 ]
  ! grep -q "/retry" "$STUB_STATE/calls.log"
}

@test "restart: the audit gate waits for the restart settle window" {
  export CANARY_RESTART_SETTLE_SECONDS=2
  t0=$(date +%s)
  restart_run
  [ "$status" -eq 0 ]
  [ $(( $(date +%s) - t0 )) -ge 2 ]
}

@test "restart: the restart command does not inherit the canary lock" {
  command -v flock >/dev/null || skip "flock not installed"
  RESTART_CMD="$FAIL_RUN; $PIDS; sleep 20 >/dev/null 2>&1 3>&- & echo \$! > '$BATS_TEST_TMPDIR/child.pid'" restart_run
  [ "$status" -eq 0 ]
  kill -0 "$(cat "$BATS_TEST_TMPDIR/child.pid")"
  run "$RUNNER" --base-url "$BASE" --only loop --timeout 1 --out "$OUT"
  [ "$status" -eq 0 ]
}

# ------------------------------------------------- manifest allowlist ---

@test "a manifest whose name is not the allowlisted name is never sent" {
  W="$BATS_TEST_TMPDIR/workflows"
  cp -r "$BATS_TEST_DIRNAME/../../test/canary/workflows" "$W"
  jq '.name = "someone-elses-workflow"' "$W/ARB-canary-loop/workflow.json" > "$W/x" && mv "$W/x" "$W/ARB-canary-loop/workflow.json"
  CANARY_WORKFLOWS_DIR="$W" run "$RUNNER" --base-url "$BASE" --only loop --out "$OUT"
  [ "$status" -ne 0 ]
  ! called "POST /workflows" || false
  ! grep -q "^PUT /workflows" "$STUB_STATE/calls.log"
}

# ------------------------------------------- child allowlist (fail closed) ---

spawn_copy() { # spawn_copy JQ: a definitions copy with the spawn manifest edited
  W="$BATS_TEST_TMPDIR/workflows"
  cp -r "$BATS_TEST_DIRNAME/../../test/canary/workflows" "$W"
  jq "$1" "$W/ARB-canary-spawn/workflow.json" > "$W/x" && mv "$W/x" "$W/ARB-canary-spawn/workflow.json"
}

@test "a spawn node without childWorkflow before an out-of-prefix one sends no write" {
  spawn_copy '.nodes = [{"id":"bad","type":"spawn_workflow","config":{"spawnMode":"fire_and_forget"}}] + .nodes
    | (.nodes[] | select(.id == "spawn-ff") | .config.childWorkflow) = "someone-elses-workflow"'
  CANARY_WORKFLOWS_DIR="$W" run "$RUNNER" --base-url "$BASE" --only spawn --out "$OUT"
  [ "$status" -ne 0 ]
  [ ! -e "$STUB_STATE/manifest-ARB-canary-spawn.json" ]
  ! called "PUT /workflows/ARB-canary-spawn" || false
  ! grep -q "^PUT /workflows/ARB-canary-spawn/files" "$STUB_STATE/calls.log"
}

@test "a spawn node without childWorkflow alone sends no write" {
  spawn_copy '.nodes = [{"id":"bad","type":"spawn_workflow","config":{"spawnMode":"fire_and_forget"}}] + .nodes'
  CANARY_WORKFLOWS_DIR="$W" run "$RUNNER" --base-url "$BASE" --only spawn --out "$OUT"
  [ "$status" -ne 0 ]
  [ ! -e "$STUB_STATE/manifest-ARB-canary-spawn.json" ]
}

@test "a spawn of an out-of-prefix workflow sends no write" {
  spawn_copy '(.nodes[] | select(.id == "spawn-wait") | .config.childWorkflow) = "someone-elses-workflow"'
  CANARY_WORKFLOWS_DIR="$W" run "$RUNNER" --base-url "$BASE" --only spawn --out "$OUT"
  [ "$status" -ne 0 ]
  [ ! -e "$STUB_STATE/manifest-ARB-canary-spawn.json" ]
}

@test "a spawn of a non-bundled ARB-canary-* workflow sends no write" {
  spawn_copy '(.nodes[] | select(.id == "spawn-wait") | .config.childWorkflow) = "ARB-canary-not-bundled"'
  CANARY_WORKFLOWS_DIR="$W" run "$RUNNER" --base-url "$BASE" --only spawn --out "$OUT"
  [ "$status" -ne 0 ]
  [ ! -e "$STUB_STATE/manifest-ARB-canary-spawn.json" ]
}

@test "with --namespace, an out-of-prefix spawn target is refused before the rewrite" {
  # The rewrite would turn it into ARB-canary-ns-t1--someone-elses-workflow,
  # which matches the prefix; the original target must be checked.
  spawn_copy '(.nodes[] | select(.id == "spawn-wait") | .config.childWorkflow) = "someone-elses-workflow"'
  CANARY_WORKFLOWS_DIR="$W" run "$RUNNER" --base-url "$BASE" --only spawn --namespace t1 --out "$OUT"
  [ "$status" -ne 0 ]
  [ ! -e "$STUB_STATE/manifest-ARB-canary-ns-t1--spawn.json" ]
  ! grep -Eq "^(POST|PUT) /workflows/ARB-canary-ns-t1--spawn(/|$| )" "$STUB_STATE/calls.log" || false
  ! grep -q "someone-elses-workflow" "$STUB_STATE/calls.log"
}

# --------------------------------------------------------- namespace ---

@test "--namespace installs and triggers ARB-canary-ns-<NS>--<name>" {
  jq '.workflowName = "ARB-canary-ns-t1--loop"' "$DEF/ARB-canary-loop-1.json" > "$OVR/ARB-canary-ns-t1--loop-1.json"
  cp "$DEF/ARB-canary-loop-1.trace.json" "$OVR/ARB-canary-ns-t1--loop-1.trace.json"
  run "$RUNNER" --base-url "$BASE" --only loop --namespace t1 --out "$OUT"
  [ "$status" -eq 0 ]
  [ "$(jq -r .name "$STUB_STATE/manifest-ARB-canary-ns-t1--loop.json")" = ARB-canary-ns-t1--loop ]
  called "POST /workflows/ARB-canary-ns-t1--loop/trigger"
  ! grep -q "ARB-canary-loop" "$STUB_STATE/calls.log" || false
  [ "$(jq -r .namespace "$OUT")" = t1 ]
}

@test "--namespace renames child workflow references" {
  run "$RUNNER" --base-url "$BASE" --only spawn --namespace t1 --timeout 1 --out "$OUT"
  [ "$(jq -r '.nodes[] | select(.type == "spawn_workflow") | .config.childWorkflow' \
    "$STUB_STATE/manifest-ARB-canary-ns-t1--spawn.json" | sort -u)" = ARB-canary-ns-t1--spawn-child ]
  [ "$(jq -r .name "$STUB_STATE/manifest-ARB-canary-ns-t1--spawn-child.json")" = ARB-canary-ns-t1--spawn-child ]
}

@test "--namespace cannot make spawn in one namespace collide with spawn-child in another" {
  # The old <name>-<NS> scheme made spawn+child-t1 and spawn-child+t1 both
  # ARB-canary-spawn-child-t1. A dash is no longer allowed in NS ...
  run "$RUNNER" --base-url "$BASE" --only spawn --namespace child-t1
  [ "$status" -eq 2 ]
  # ... and the closest legal namespace yields a different name.
  run "$RUNNER" --base-url "$BASE" --only spawn --namespace childt1 --timeout 1 --out "$OUT"
  run "$RUNNER" --base-url "$BASE" --only spawn --namespace t1 --timeout 1 --out "$OUT"
  # four distinct workflows: no install overwrote another namespace's
  [ -e "$STUB_STATE/manifest-ARB-canary-ns-childt1--spawn.json" ]
  [ -e "$STUB_STATE/manifest-ARB-canary-ns-t1--spawn-child.json" ]
  [ "$(ls "$STUB_STATE"/manifest-*.json | wc -l)" -eq 4 ]
}

@test "--namespace rejects unsafe values" {
  for ns in "../x" "a-b" "a--b" "A1" ""; do
    run "$RUNNER" --base-url "$BASE" --namespace "$ns"
    [ "$status" -eq 2 ]
  done
}

# ------------------------------------- pause: arrival signal from the step ---

@test "the gated runs get the callback URL and their own workflow name" {
  run "$RUNNER" --base-url "$BASE" --only pause --out "$OUT"
  [ "$status" -eq 0 ]
  [ "$(jq -r .variables.api "$STUB_STATE/trigger-ARB-canary-pause-1.json")" = "$BASE" ]
  [ "$(jq -r .variables.wf "$STUB_STATE/trigger-ARB-canary-pause-1.json")" = ARB-canary-pause ]
}

@test "--callback-url overrides the URL the steps report to" {
  run "$RUNNER" --base-url "$BASE" --callback-url http://127.0.0.1:2 --only pause --out "$OUT"
  [ "$status" -eq 0 ]
  [ "$(jq -r .variables.api "$STUB_STATE/trigger-ARB-canary-pause-1.json")" = http://127.0.0.1:2 ]
}

@test "pause is sent only after the gated step reported its arrival" {
  run "$RUNNER" --base-url "$BASE" --only pause --out "$OUT"
  [ "$status" -eq 0 ]
  for n in 1 2; do
    seen="$(line_of "GET /workflows/ARB-canary-pause/files/arrived/$(gate_of "ARB-canary-pause-$n" gate)")"
    [ -n "$seen" ]
    [ "$seen" -lt "$(line_of "POST /instances/ARB-canary-pause-$n/pause")" ]
  done
}

@test "pause is never sent when the gated step does not report arrival" {
  export STUB_NO_ARRIVE=1
  run "$RUNNER" --base-url "$BASE" --only pause --timeout 2 --out "$OUT"
  [ "$status" -ne 0 ]
  [[ "$(scenario ARB-canary-pause detail)" == *"arriv"* ]]
  no_instance_mutations
}

@test "restart is never run before the gated step reported its arrival" {
  export STUB_NO_ARRIVE=1
  marker="$BATS_TEST_TMPDIR/restarted"
  RESTART_CMD="touch '$marker'" restart_run --timeout 2
  [ "$status" -ne 0 ]
  [ ! -e "$marker" ]
}

# ------------------------------- restart: pids tied to the served URL ---

@test "restart: an old pid that was not serving the URL is refused" {
  echo 999999 > "$STUB_STATE/listener.pid"
  restart_run
  [ "$status" -ne 0 ]
  [[ "$(scenario ARB-canary-restart detail)" == *"serving"* ]]
  ! grep -q "/retry" "$STUB_STATE/calls.log"
}

@test "restart: a new pid that is not serving the URL is refused" {
  RESTART_CMD="$FAIL_RUN; echo ARB_CANARY_OLD_PID=$DEAD; echo ARB_CANARY_NEW_PID=$LIVE" restart_run
  [ "$status" -ne 0 ]
  [[ "$(scenario ARB-canary-restart detail)" == *"serving"* ]]
  ! grep -q "/retry" "$STUB_STATE/calls.log"
}

@test "restart: a non-loopback base URL is refused before restarting" {
  marker="$BATS_TEST_TMPDIR/restarted"
  BASE="http://canary.invalid:1"
  RESTART_CMD="touch '$marker'" restart_run
  [ "$status" -ne 0 ]
  [[ "$(scenario ARB-canary-restart detail)" == *"loopback"* ]]
  [ ! -e "$marker" ]
}

@test "every API request connects directly: no curl config file, no proxy" {
  run "$RUNNER" --base-url http://127.0.0.1:9090 --only nodes --out "$BATS_TEST_TMPDIR/out.json"
  [ -s "$STUB_STATE/argv.log" ]
  while IFS= read -r line; do
    [[ "$line" == "-q "* ]]
    [[ "$line" == *"--noproxy *"* ]]
  done < "$STUB_STATE/argv.log"
}
