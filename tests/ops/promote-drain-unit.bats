#!/usr/bin/env bats
# promote-prod.sh Task 14, the cases a live server cannot stage on demand:
# pause, sweep, cleanup and drain against a fake server whose instances live
# in a small SQLite database (the columns the script reads), and a fake
# /proc. Plan: docs/plans/2026-12-09-promote-prod-build.md, Task 14.

A=aaaaaaaa-0000-4000-8000-000000000001
B=bbbbbbbb-0000-4000-8000-000000000002
C=cccccccc-0000-4000-8000-000000000003

setup() {
  PROMOTE_SOURCE_ONLY=1 source "$BATS_TEST_DIRNAME/../../scripts/ops/promote-prod.sh"
  OWNER_REPORT_ARMED=1 # bats owns the EXIT trap; the hook's own tests arm it for real in a subshell
  F="$BATS_TEST_TMPDIR"
  PROMOTE_DIR="$F/p1"; mkdir -p "$PROMOTE_DIR" "$F/proc/100/task/100"
  : > "$F/proc/100/task/100/children"
  PROMOTE_PROC="$F/proc" SRV_PID=100 SRV_BROWSER=/nonexistent SRV_DB="$F/db"
  DRAIN_GAP=1 SWEEP_EVERY=1
  HOLD='{"held":true,"configured":true,"walkers":[],"turns":[],"quiet":true}'
  sqlite3 "$SRV_DB" "CREATE TABLE instances (id TEXT PRIMARY KEY, state TEXT, parent_instance_id TEXT,
    paused_by_instance_id TEXT, paused_from_state TEXT, waiting_until TEXT, webhook_token TEXT,
    webhook_received_at TEXT, updated_at INTEGER DEFAULT 0)"
  # The script's own srv_req and hold_report give way to the fake server.
  srv_req() { fake_srv_req "$@"; }
  hold_report() { fake_hold_report "$@"; }
}

fake_hold_report() { printf '%s' "$HOLD"; }
db() { sqlite3 "$SRV_DB" "$@"; }
add() { # add <id> <state> [parent]
  local p=NULL; [ -z "${3:-}" ] || p="'$3'"
  db "INSERT INTO instances (id, state, parent_instance_id) VALUES ('$1', '$2', $p)"
}
st() { db "SELECT state FROM instances WHERE id = '$1'"; }
touch_row() { db "UPDATE instances SET updated_at = updated_at + 1 WHERE id = '$1'"; }
posts() { grep -c "^POST $1 $2\$" "$F/log" 2>/dev/null || true; } # posts <op> <id>

# srv_req: the fake server. A pause of a running instance pauses it and
# cascades to its running or waiting children (marking them); a pause of a
# cascade-paused instance claims the mark (200), as the engine does; any
# other pause is 409. A resume restores the instance and its cascades.
fake_srv_req() {
  local m="$1" p="$2" id
  case "$m $p" in
    "GET /api/v1/instances?"*)
      echo "GET list" >> "$F/log"
      printf '200 %s' "$(db -json "SELECT id, state, parent_instance_id AS parentInstanceId FROM instances ORDER BY rowid DESC" | jq -cs '.[0] // []')" ;;
    "GET /api/v1/instances/"*)
      id="${p##*/}"; echo "GET $id" >> "$F/log"
      if [ -f "$F/fail-get-$id" ]; then printf '500 {}'; return 0; fi
      if [ -f "$F/script-$id" ] && [ -s "$F/script-$id" ]; then # scripted states, one per read
        db "UPDATE instances SET state = '$(head -1 "$F/script-$id")' WHERE id = '$id'"; sed -i 1d "$F/script-$id"
      fi
      printf '200 %s' "$(db -json "SELECT id, state FROM instances WHERE id = '$id'" | jq -c '.[0]')" ;;
    "POST /api/v1/instances/"*/pause)
      id="${p%/pause}"; id="${id##*/}"; echo "POST pause $id" >> "$F/log"
      [ ! -f "$F/lose-$id" ] || { db "UPDATE instances SET state = 'paused' WHERE id = '$id'"; printf '000 '; return 0; }
      case "$(db "SELECT state || '/' || IFNULL(paused_by_instance_id, '') FROM instances WHERE id = '$id'")" in
        running/)
          db "UPDATE instances SET state = 'paused', updated_at = updated_at + 1 WHERE id = '$id';
              UPDATE instances SET paused_from_state = state, state = 'paused', paused_by_instance_id = '$id', updated_at = updated_at + 1
                WHERE parent_instance_id = '$id' AND state IN ('running', 'waiting')"
          printf '200 {}' ;;
        paused/?*) db "UPDATE instances SET paused_by_instance_id = NULL, updated_at = updated_at + 1 WHERE id = '$id'"; printf '200 {}' ;;
        *) printf '409 {}' ;;
      esac ;;
    "POST /api/v1/instances/"*/resume)
      id="${p%/resume}"; id="${id##*/}"; echo "POST resume $id" >> "$F/log"
      [ "$(st "$id")" = paused ] || { printf '409 {}'; return 0; }
      db "UPDATE instances SET state = 'running', updated_at = updated_at + 1 WHERE id = '$id';
          UPDATE instances SET state = paused_from_state, paused_by_instance_id = NULL, paused_from_state = NULL
            WHERE paused_by_instance_id = '$id'"
      printf '200 {}' ;;
    *) printf '404 {}' ;;
  esac
}

# --- finding 1: the drain's result is the clean look, never a later read

@test "the drain lists as ended exactly what its last clean look saw, reading nothing after it" {
  add "$A" running; add "$B" running
  pause_manifest; pause_running later
  printf 'paused\ncompleted\n' > "$F/script-$B"
  : > "$F/log"
  drain later
  [ "$(journal_get '.ended_owned | join(" ")')" = "$B" ]
  # Each owned instance read once per look, two looks, nothing after.
  [ "$(grep -c "^GET $A\$" "$F/log")" = 2 ]
  [ "$(grep -c "^GET $B\$" "$F/log")" = 2 ]
}

@test "an owned instance that cannot be read is not clean" {
  add "$A" running
  pause_manifest; pause_running later
  touch "$F/fail-$A" "$F/fail-get-$A"
  run drain_clean later
  [ "$status" -ne 0 ]
  [[ "$output" == *"cannot read $A (500)"* ]]
}

@test "a drain look that cannot read the journal is not clean" {
  add "$A" running
  pause_manifest; pause_running later
  printf 'not json' > "$PROMOTE_DIR/state.json"
  run drain_clean later
  [ "$status" -ne 0 ]
}

@test "a drain look without the journal's ownership list is not clean" {
  add "$A" running
  pause_manifest; pause_running later
  rm "$PROMOTE_DIR/state.json"
  run drain_clean later
  [ "$status" -ne 0 ]
  printf '{"manifest":[],"owned":null}\n' > "$PROMOTE_DIR/state.json"
  run drain_clean later
  [ "$status" -ne 0 ]
  run sweep_new_running
  [ "$status" -ne 0 ]
}

@test "a manifest that is not a list is no journal" {
  printf '{"manifest":null,"owned":[]}\n' > "$PROMOTE_DIR/state.json"
  run drain_clean later
  [ "$status" -ne 0 ]
}

@test "a drain whose journal vanishes before its last write fails rather than recreate it" {
  add "$A" running
  pause_manifest; pause_running later
  eval "orig_$(declare -f drain_clean)"
  looks=0
  drain_clean() { orig_drain_clean "$@" || return 1; looks=$((looks + 1)); [ "$looks" -lt 2 ] || rm -f "$PROMOTE_DIR/state.json"; }
  run drain later
  [ "$status" -ne 0 ]
  [ ! -e "$PROMOTE_DIR/state.json" ] || [ "$(jq -r '.phase' "$PROMOTE_DIR/state.json")" != drained ]
}

# --- finding 2, as amended by decision 0088: cleanup resumes nothing

@test "cleanup leaves alone an owned pause someone touched since, and one that ended" {
  add "$A" running; add "$B" running; add "$C" running
  pause_manifest; pause_running later
  touch_row "$A"                                                # resumed and re-paused by an operator
  db "UPDATE instances SET state = 'completed' WHERE id = '$B'" # ended on its own
  run stop_for_owner "test"
  [ "$status" -ne 0 ]
  [ "$(grep -c '^POST resume' "$F/log" || true)" = 0 ]          # decision 0088: nothing is resumed
  [ "$(st "$A")" = paused ]
  grep -q -- "- paused by this promotion (paused).*$A" "$PROMOTE_DIR/notify.md"
  grep -q -- "- paused by this promotion (completed).*$B" "$PROMOTE_DIR/notify.md"
}

@test "cleanup lists the cascades of a root it cannot resume" {
  add "$A" running; add "$B" running "$A"
  pause_manifest; pause_running later
  db "UPDATE instances SET state = 'completed' WHERE id = '$A'"
  run stop_for_owner "test"
  [ "$status" -ne 0 ]
  [ "$(posts resume "$A")" = 0 ]
  grep -q "$B" "$PROMOTE_DIR/notify.md"
}

# --- finding 3: the sweep pauses roots only, re-read before each pause

@test "the sweep pauses a new parent and never claims its child's cascade" {
  pause_manifest
  add "$A" running; add "$B" running "$A"
  sweep_new_running
  [ "$(posts pause "$A")" = 1 ]
  [ "$(posts pause "$B")" = 0 ]
  [ "$(db "SELECT paused_by_instance_id FROM instances WHERE id = '$B'")" = "$A" ]
  [ "$(journal_get "[.owned[] | select(.id == \"$B\" and .root)] | length")" = 0 ]
}

@test "an instance listed running but paused by the time of its pause is not claimed" {
  add "$A" running
  pause_manifest
  db "UPDATE instances SET state = 'paused', paused_by_instance_id = '$C' WHERE id = '$A'" # another pause's cascade
  pause_running later
  [ "$(posts pause "$A")" = 0 ]
  [ "$(db "SELECT paused_by_instance_id FROM instances WHERE id = '$A'")" = "$C" ]
}

@test "the sweep pauses only the parent whichever order the list has" {
  pause_manifest
  add "$B" running "$A"; add "$A" running # newest first: the parent is listed first
  sweep_new_running
  [ "$(posts pause "$A")" = 1 ]
  [ "$(posts pause "$B")" = 0 ]
  db "DELETE FROM instances"; rm -f "$F/log" "$PROMOTE_DIR/state.json"
  pause_manifest
  add "$A" running; add "$B" running "$A" # the child is listed first
  sweep_new_running
  [ "$(posts pause "$A")" = 1 ]
  [ "$(posts pause "$B")" = 0 ]
}

# --- findings 4 and 9: registrations, each predicate on its own

@test "a cascade that was waiting stops for the owner" {
  add "$A" running; add "$B" waiting "$A"
  pause_manifest
  run pause_running later
  [ "$status" -ne 0 ]
  [[ "$output" == *"stop for the owner"* ]]
  [[ "$output" == *"$B"* ]]
}

@test "a running cascade with a timer registration stops for the owner" {
  add "$A" running; add "$B" running "$A"
  db "UPDATE instances SET waiting_until = 'x' WHERE id = '$B'"
  pause_manifest
  run pause_running later
  [ "$status" -ne 0 ]
  [[ "$output" == *"$B"* ]]
}

@test "a running cascade with an open webhook registration stops for the owner" {
  add "$A" running; add "$B" running "$A"
  db "UPDATE instances SET webhook_token = 't' WHERE id = '$B'"
  pause_manifest
  run pause_running later
  [ "$status" -ne 0 ]
  [[ "$output" == *"$B"* ]]
}

@test "a used webhook registration does not stop" {
  add "$A" running; add "$B" running "$A"
  db "UPDATE instances SET webhook_token = 't', webhook_received_at = 'x' WHERE id = '$B'"
  pause_manifest
  pause_running later
}

@test "a root that holds a registration when paused stops for the owner" {
  add "$A" running
  db "UPDATE instances SET waiting_until = 'x' WHERE id = '$A'"
  pause_manifest
  run pause_running later
  [ "$status" -ne 0 ]
  [[ "$output" == *"$A"* ]]
}

@test "the drain stops for the owner when any instance is paused from waiting, ours or not" {
  add "$A" running; add "$C" paused
  pause_manifest; pause_running later
  db "UPDATE instances SET paused_from_state = 'waiting', paused_by_instance_id = '$B' WHERE id = '$C'"
  run drain later
  [ "$status" -ne 0 ]
  [[ "$output" == *"stop for the owner"* ]]
  [[ "$output" == *"$C"* ]]
}

@test "the drain stops for the owner when any paused instance holds a registration, ours or not" {
  add "$A" running; add "$C" paused
  pause_manifest; pause_running later
  db "UPDATE instances SET webhook_token = 't' WHERE id = '$C'"
  run drain later
  [ "$status" -ne 0 ]
  [[ "$output" == *"stop for the owner"* ]]
  [[ "$output" == *"$C"* ]]
}

# --- finding 6: the answer and ownership land in one journal write

@test "a lost pause answer is journalled with the instance as possibly ours, in one write" {
  add "$A" running
  pause_manifest
  touch "$F/lose-$A"
  journal_write() { printf '%s\n' "$1" >> "$F/writes"; printf '%s\n' "$1" > "$PROMOTE_DIR/state.json"; }
  run pause_running later
  [ "$status" -ne 0 ]
  # The first state holding the answer already holds the ownership.
  first="$(jq -c --arg a "$A" 'select([.intents[]? | select(.kind == "answer" and .instance == $a)] | length > 0)' "$F/writes" | head -1)"
  [ "$(jq -r --arg a "$A" '[.owned[]? | select(.id == $a and .unconfirmed)] | length' <<< "$first")" = 1 ]
  [ "$(posts resume "$A")" = 0 ] # never resumed: it may not be ours
}

@test "a pause's intent is journalled before the request and its ownership with its answer" {
  add "$A" running
  pause_manifest
  journal_write() { printf '%s\n' "$1" >> "$F/writes"; printf '%s\n' "$1" > "$PROMOTE_DIR/state.json"; }
  srv_req() {
    if [ "$1" = POST ]; then journal_get "[.intents[] | select(.kind == \"intent\" and .op == \"pause\")] | length" > "$F/intents-at-post"; fi
    fake_srv_req "$@"
  }
  pause_running later
  [ "$(cat "$F/intents-at-post")" = 1 ]
  first="$(jq -c --arg a "$A" 'select([.intents[]? | select(.kind == "answer" and .instance == $a)] | length > 0)' "$F/writes" | head -1)"
  [ "$(jq -r --arg a "$A" '[.owned[]? | select(.id == $a and .root)] | length' <<< "$first")" = 1 ]
}

# --- finding 7: the deadline before success, and no sweep after it

@test "a drain past its deadline times out even when its look is clean" {
  add "$A" running
  pause_manifest; pause_running later
  PROMOTE_DRAIN_TIMEOUT=1 SWEEP_EVERY=2
  : > "$F/log"
  run drain later
  [ "$status" -ne 0 ]
  [[ "$output" == *"did not drain"* ]]
  [ "$(journal_get .phase)" = needs_owner ]
  [ "$(grep -c '^GET list$' "$F/log")" = 1 ] # one sweep, none after the deadline
}

@test "a pass that ends past the deadline neither succeeds nor pauses" {
  add "$A" running
  pause_manifest; pause_running later
  PROMOTE_DRAIN_TIMEOUT=6 SWEEP_EVERY=1 # the second sweep starts near 4 s and ends near 7 s
  # Every sweep listing takes 3 s and finds a new instance.
  eval "orig_$(declare -f sweep_new_running)"
  n=0
  sweep_new_running() { /bin/sleep 3; n=$((n + 1)); add "$(printf 'dddddddd-0000-4000-8000-%012d' "$n")" running; orig_sweep_new_running; }
  : > "$F/log"
  run drain later
  [ "$status" -ne 0 ]
  [[ "$output" == *"did not drain"* ]]
  ! grep -q '"drained"' <<< "$(journal_get .phase)"
  # Pauses happen only while the deadline is ahead.
  [ "$(grep -c '^POST pause' "$F/log")" -le 1 ]
}

@test "no pause is sent once the deadline passes during the read before it" {
  add "$A" running
  pause_manifest
  DRAIN_DEADLINE=$(( $(date +%s) + 2 ))
  eval "orig_$(declare -f srv_req)"
  srv_req() { [ "$1" != GET ] || [[ "$2" == *"?"* ]] || /bin/sleep 3; orig_srv_req "$@"; }
  sweep_new_running || true
  [ "$(posts pause "$A")" = 0 ]
}

@test "no pause is sent when the deadline passes while its intent is written" {
  add "$A" running
  pause_manifest
  DRAIN_DEADLINE=$(( $(date +%s) + 2 ))
  eval "orig_$(declare -f intent)"
  intent() { orig_intent "$@"; /bin/sleep 3; }
  sweep_new_running || true
  [ "$(posts pause "$A")" = 0 ]
  [ "$(journal_get "[.intents[] | select(.kind == \"answer\" and .instance == \"$A\" and .code == \"not_sent\")] | length")" = 1 ]
}

@test "cleanup past the deadline resumes nothing and reports the timeout" {
  add "$A" running
  pause_manifest; pause_running later
  DRAIN_DEADLINE=$(( $(date +%s) - 1 ))
  run stop_for_owner "a registration"
  [ "$status" -ne 0 ]
  [[ "$output" == *"deadline"* ]]
  [ "$(posts resume "$A")" = 0 ]
  [ "$(journal_get .phase)" = needs_owner ]
}

@test "a child that ended without our mark is not reported as ended under our pause" {
  add "$A" running
  pause_manifest; pause_running later
  add "$C" completed "$A"
  run drain later
  [ "$status" -eq 0 ]
  [ "$(journal_get '.ended_owned | index("'"$C"'") == null')" = true ]
}

@test "a late cascade that was cancelled is reported as ended by the drain" {
  add "$A" running
  pause_manifest; pause_running later
  add "$C" cancelled "$A"; db "UPDATE instances SET paused_by_instance_id = '$A' WHERE id = '$C'"
  run drain later
  [ "$status" -eq 0 ]
  [ "$(journal_get '.ended_beneath | index("'"$C"'") != null')" = true ]
}

@test "a first promotion's cleanup past the deadline keeps the unfenced warning" {
  add "$A" running
  pause_manifest; pause_running later
  PROMOTE_DRAIN_TIMEOUT=2 SWEEP_EVERY=1
  registered_paused() { /bin/sleep 3; echo "$A"; }
  run drain first
  [ "$status" -ne 0 ]
  [[ "$output" == *"admission was not fenced"* ]]
  [ "$(posts resume "$A")" = 0 ]
}

@test "an expired drain times out without resuming anything, even with a registration" {
  add "$A" running
  pause_manifest; pause_running later
  PROMOTE_DRAIN_TIMEOUT=2 SWEEP_EVERY=1
  eval "orig_$(declare -f sweep_new_running)"
  sweep_new_running() { /bin/sleep 3; db "UPDATE instances SET waiting_until = 'x' WHERE id = '$A'"; orig_sweep_new_running; }
  run drain later
  [ "$status" -ne 0 ]
  [[ "$output" == *"did not drain"* ]]
  [ "$(posts resume "$A")" = 0 ]
}

# --- finding 5: at most one layout browser is exempt

@test "two children that each look like the layout browser block the drain" {
  pause_manifest
  layout_browser_child() { return 0; }
  printf '201 202' > "$F/proc/100/task/100/children"
  run drain_clean later
  [ "$status" -ne 0 ]
  [[ "$output" == *"child processes"* ]]
  printf '201' > "$F/proc/100/task/100/children"
  drain_clean later
}

# --- finding 8: the announcement is acknowledged only by a later run's flag

@test "a first promotion stops after writing its announcement even when already flagged" {
  add "$A" running
  pause_manifest
  PROMOTE_ANNOUNCED=1
  run pause_running first
  [ "$status" -ne 0 ]
  [[ "$output" == *"--announced"* ]]
  [ "$(posts pause "$A")" = 0 ]
  run pause_running first
  [ "$status" -eq 0 ]
  [ "$(posts pause "$A")" = 1 ]
}

@test "an inherited PROMOTE_ANNOUNCED is ignored; only the flag sets it" {
  local sc="$BATS_TEST_DIRNAME/../../scripts/ops/promote-prod.sh"
  run env PROMOTE_ANNOUNCED=1 bash -c 'PROMOTE_SOURCE_ONLY=1 source "$1"; echo "ANN=$PROMOTE_ANNOUNCED"' _ "$sc"
  [ "$output" = "ANN=0" ]
  # main parses the flag: stop it where it would take the lock.
  run env PROMOTE_ANNOUNCED=0 bash -c 'PROMOTE_SOURCE_ONLY=1 source "$1"; take_lock() { echo "ANN=$PROMOTE_ANNOUNCED"; exit 0; }; main run --target "disposable:$2" --foreground "${@:3}"' _ "$sc" "$F/x" --announced
  [ "$output" = "ANN=1" ]
  run env PROMOTE_ANNOUNCED=1 bash -c 'PROMOTE_SOURCE_ONLY=1 source "$1"; take_lock() { echo "ANN=$PROMOTE_ANNOUNCED"; exit 0; }; main run --target "disposable:$2" --foreground' _ "$sc" "$F/x"
  [ "$output" = "ANN=0" ]
  run bash "$sc" run --target "disposable:$F/x" --announced --announced
  [[ "$output" == *"--announced given more than once"* ]]
}

# --- decision 0088: fail closed, resume nothing, list everything

@test "0088: cleanup resumes nothing and lists every root it paused, confirmed or not" {
  add "$A" running; add "$B" running
  pause_manifest; pause_running later
  journal_set pause "$(journal_next '{owned: (.owned + [{id: $c, root: true, unconfirmed: true}])}' --arg c "$C")"
  run stop_for_owner "test"
  [ "$status" -ne 0 ]
  [ "$(grep -c '^POST resume' "$F/log" || true)" = 0 ]
  [ "$(journal_get '[.intents[]? | select(.op == "resume")] | length')" = 0 ]
  for i in "$A" "$B" "$C"; do grep -q -- "- paused by this promotion.*$i" "$PROMOTE_DIR/notify.md"; done
  [ "$(st "$A")" = paused ]
  [[ "$output" == *"nothing was resumed"* ]]
}

@test "0088: cleanup lists paused and ended runs beneath its roots at any depth, whoever marked them" {
  add "$A" running
  pause_manifest; pause_running later
  add "$B" completed "$A"; add "$C" paused "$B"
  D=dddddddd-0000-4000-8000-000000000004; add "$D" cancelled "$C"
  db "UPDATE instances SET paused_by_instance_id = 'eeeeeeee-0000-4000-8000-000000000005' WHERE id = '$D'"
  run stop_for_owner "test"
  grep -q -- "- paused under a root this promotion paused.*$C" "$PROMOTE_DIR/notify.md"
  grep -q -- "- ended under a root this promotion paused.*$B" "$PROMOTE_DIR/notify.md"
  grep -q -- "- ended under a root this promotion paused.*$D" "$PROMOTE_DIR/notify.md"
}

@test "0088: the drain is not clean while a run beneath a paused root is running, waiting or queued" {
  for s in running waiting queued; do
    db "DELETE FROM instances"; rm -f "$PROMOTE_DIR/state.json" "$PROMOTE_DIR/notify.md"
    add "$A" running
    pause_manifest; pause_running later
    add "$B" completed "$A"; add "$C" "$s" "$B"
    run drain_clean later
    [ "$status" -ne 0 ]
    [[ "$output" == *"$C"*"$s"* ]]
  done
  db "UPDATE instances SET state = 'paused' WHERE id = '$C'"
  run drain_clean later
  [ "$status" -eq 0 ]
}

@test "0088: runs that ended beneath a root are reported without a claim of whose pause it was" {
  add "$A" running
  pause_manifest; pause_running later
  add "$B" completed "$A"; add "$C" cancelled "$A"
  db "UPDATE instances SET paused_by_instance_id = '$A' WHERE id = '$C'"
  run drain later
  [ "$status" -eq 0 ]
  [ "$(journal_get '.ended_beneath | sort | join(" ")')" = "$(printf '%s\n' "$B" "$C" | sort | tr '\n' ' ' | sed 's/ $//')" ]
  [ "$(journal_get '.ended_owned | length')" = 0 ]
  grep -q -- "- ended under a root this promotion paused.*$B" "$PROMOTE_DIR/notify.md"
  ! grep -q "paused by this promotion, then ended.*$B" "$PROMOTE_DIR/notify.md"
}

@test "0088: a cancelled run's old mark is never read as a new cascade" {
  add "$A" running
  add "$C" cancelled "$A"
  db "UPDATE instances SET paused_by_instance_id = '$A', paused_from_state = 'waiting' WHERE id = '$C'"
  pause_manifest
  run pause_running later
  [ "$status" -eq 0 ]
  [ "$(journal_get .phase)" != needs_owner ]
}

# --- decision 0088, second review

@test "0088: a drain timeout lists every paused root and every run beneath it" {
  add "$A" running
  pause_manifest; pause_running later
  add "$B" completed "$A"; add "$C" paused "$B"
  PROMOTE_DRAIN_TIMEOUT=1 SWEEP_EVERY=2
  run drain later
  [ "$status" -ne 0 ]
  grep -q -- "- paused by this promotion.*$A" "$PROMOTE_DIR/notify.md"
  grep -q -- "- ended under a root this promotion paused.*$B" "$PROMOTE_DIR/notify.md"
  grep -q -- "- paused under a root this promotion paused.*$C" "$PROMOTE_DIR/notify.md"
}

@test "0088: a pause never recreates a lost ownership list" {
  add "$A" running; add "$B" running
  pause_manifest
  pause_one "$A"
  journal_write "$(journal_next 'del(.owned)')"
  run pause_one "$B"
  [ "$status" -ne 0 ]
  [ "$(journal_get '.owned | type')" = null ]
  [ "$(posts pause "$B")" = 0 ] # refused before anything is paused
  [ "$(st "$B")" = running ]
}

@test "0088: cleanup without an ownership list says its inventory is incomplete" {
  add "$A" running
  pause_manifest; pause_running later
  journal_write "$(journal_next 'del(.owned)')"
  run stop_for_owner "test"
  [ "$status" -ne 0 ]
  grep -q -- "inventory incomplete" "$PROMOTE_DIR/notify.md"
  [ "$(journal_get .phase)" = needs_owner ]
}

@test "0088: a run the sweep paused and that ended is reported once, as this promotion's" {
  add "$A" running
  pause_manifest; pause_running later
  add "$B" running "$A"
  sweep_new_running
  db "UPDATE instances SET state = 'completed' WHERE id = '$B'"
  run drain later
  [ "$status" -eq 0 ]
  [ "$(journal_get '.ended_owned | index("'"$B"'") != null')" = true ]
  [ "$(journal_get '.ended_beneath | index("'"$B"'") == null')" = true ]
}

@test "0088: a read failure after a pause stops for the owner with the inventory" {
  add "$A" running
  pause_manifest
  row_of() { return 1; }
  run pause_one "$A"
  [ "$status" -ne 0 ]
  [ "$(journal_get .phase)" = needs_owner ]
  grep -q -- "- paused by this promotion.*$A" "$PROMOTE_DIR/notify.md"
}

@test "0088: a failed read of the runs beneath still records needs_owner, marked incomplete" {
  add "$A" running
  pause_manifest; pause_running later
  beneath() { return 1; }
  run stop_for_owner "test"
  [ "$status" -ne 0 ]
  grep -q -- "inventory incomplete" "$PROMOTE_DIR/notify.md"
  [ "$(journal_get .phase)" = needs_owner ]
}

# --- decision 0088, third review: one exit hook for every stop after a pause

@test "0088: a failed sweep listing after a pause stops for the owner with the inventory" {
  add "$A" running
  pause_manifest
  run eval 'OWNER_REPORT_ARMED=0; pause_running later; srv_instances() { return 1; }; sweep_new_running'
  [ "$status" -ne 0 ]
  [ "$(journal_get .phase)" = needs_owner ]
  grep -q -- "- paused by this promotion.*$A" "$PROMOTE_DIR/notify.md"
}

@test "0088: a failed registration read in the drain stops for the owner with the inventory" {
  add "$A" running
  pause_manifest
  run eval 'OWNER_REPORT_ARMED=0; pause_running later; registered_paused() { return 1; }; drain later'
  [ "$status" -ne 0 ]
  [ "$(journal_get .phase)" = needs_owner ]
  grep -q -- "- paused by this promotion.*$A" "$PROMOTE_DIR/notify.md"
}

@test "0088: an error before any pause is not reported as a stop for the owner" {
  add "$A" running
  pause_manifest
  run eval 'OWNER_REPORT_ARMED=0; arm_owner_report; die "before anything"'
  [ "$status" -ne 0 ]
  [ "$(journal_get .phase)" != needs_owner ]
}

@test "0088: a pause answered after the ownership list vanished is still recorded" {
  add "$A" running
  pause_manifest; pause_running later
  add "$B" running # started after the first pause, as the sweep finds one
  eval "orig_$(declare -f intent)"
  intent() { orig_intent "$@"; journal_write "$(journal_next 'del(.owned)')"; }
  run pause_one "$B"
  [ "$status" -ne 0 ]
  [ "$(journal_get "[.intents[] | select(.kind == \"answer\" and .op == \"pause\" and .instance == \"$B\")] | length")" = 1 ]
}

@test "0088: an owned run read as paused that ends before the hierarchy read is reported as ended" {
  add "$A" running
  pause_manifest; pause_running later
  add "$B" running "$A"; sweep_new_running
  eval "orig_$(declare -f srv_req)"
  srv_req() { # the API still says paused; the row has completed by the time the hierarchy is read
    if [ "$1 $2" = "GET /api/v1/instances/$B" ]; then printf '200 {"id":"%s","state":"paused"}' "$B"; db "UPDATE instances SET state = 'completed' WHERE id = '$B'"; return 0; fi
    orig_srv_req "$@"
  }
  drain_clean later > /dev/null
  printf '%s\n' "${DRAIN_ENDED[@]}" | grep -qx "$B"
}

@test "0088: the inventory lists a run this promotion paused once, as its own" {
  add "$A" running
  pause_manifest; pause_running later
  add "$B" running "$A"; sweep_new_running
  db "UPDATE instances SET state = 'completed' WHERE id = '$B'"
  run stop_for_owner "test"
  [ "$(grep -c -- "$B" "$PROMOTE_DIR/notify.md")" = 1 ]
  grep -q -- "- paused by this promotion (completed).*$B" "$PROMOTE_DIR/notify.md"
}

# --- decision 0088, fourth review: the hook never depends on the journal

@test "0088: a lost journal after a pause still stops for the owner, marked incomplete" {
  add "$A" running
  pause_manifest
  run eval 'OWNER_REPORT_ARMED=0; pause_running later; rm -f "$PROMOTE_DIR/state.json"; srv_instances() { return 1; }; sweep_new_running'
  [ "$status" -ne 0 ]
  grep -q -- "inventory incomplete" "$PROMOTE_DIR/notify.md"
  [ "$(journal_get .phase)" = needs_owner ]
}

@test "0088: SIGTERM after a pause stops for the owner with the inventory" {
  add "$A" running
  pause_manifest
  ( OWNER_REPORT_ARMED=0; pause_running later; /bin/sleep 3 ) &
  local pid=$!
  /bin/sleep 1
  kill -TERM "$pid"
  wait "$pid" || true
  [ "$(journal_get .phase)" = needs_owner ]
  grep -q -- "- paused by this promotion.*$A" "$PROMOTE_DIR/notify.md"
}

@test "0088: a pause whose answer was never recorded is listed as possibly paused" {
  add "$A" running
  pause_manifest
  run eval 'OWNER_REPORT_ARMED=0; pause_answer() { exit 1; }; pause_running later' # a failed answer write exits, as journal_next does
  [ "$status" -ne 0 ]
  grep -q -- "- possibly paused by this promotion.*$A" "$PROMOTE_DIR/notify.md"
}

@test "0088: an unwritable notification still records needs_owner" {
  add "$A" running
  pause_manifest
  run eval 'OWNER_REPORT_ARMED=0; pause_running later; notify() { die "cannot write"; }; registered_paused() { return 1; }; drain later'
  [ "$status" -ne 0 ]
  [ "$(journal_get .phase)" = needs_owner ]
}

@test "0088: nothing is paused unless the owner report is armed" {
  add "$A" running
  pause_manifest
  OWNER_REPORT_ARMED=0
  arm_owner_report() { :; } # never arms
  run pause_one "$A"
  [ "$status" -ne 0 ]
  [ "$(posts pause "$A")" = 0 ]
}

@test "0088: an inherited environment cannot preset the hook's flags" {
  run env OWNER_REPORT_ARMED=1 PAUSE_SENT=1 bash -c 'PROMOTE_SOURCE_ONLY=1 source "$1"; echo "$OWNER_REPORT_ARMED $PAUSE_SENT"' _ "$BATS_TEST_DIRNAME/../../scripts/ops/promote-prod.sh"
  [ "$output" = "0 0" ]
}

# --- decision 0107: the last three report edges

@test "0107: a journal that cannot be written still gets the inventory out" {
  add "$A" running
  pause_manifest
  run eval 'OWNER_REPORT_ARMED=0; pause_running later; journal_write() { die "journal: cannot write"; }; srv_instances() { return 1; }; sweep_new_running'
  [ "$status" -ne 0 ]
  grep -q -- "- paused by this promotion.*$A" "$PROMOTE_DIR/notify.md"
  grep -q -- "- stopped for the owner" "$PROMOTE_DIR/notify.md"
}

@test "0107: runs beneath a possibly paused root are listed too" {
  add "$A" running
  add "$B" paused "$A"; add "$C" completed "$B"
  pause_manifest
  run eval 'OWNER_REPORT_ARMED=0; pause_answer() { exit 1; }; pause_running later'
  [ "$status" -ne 0 ]
  grep -q -- "- possibly paused by this promotion.*$A" "$PROMOTE_DIR/notify.md"
  grep -q -- "- paused under a root this promotion paused.*$B" "$PROMOTE_DIR/notify.md"
  grep -q -- "- ended under a root this promotion paused.*$C" "$PROMOTE_DIR/notify.md"
}

@test "0107: a signal during the hook's cleanup does not cut it short" {
  add "$A" running
  pause_manifest
  # hook_pid is the hook's own pid (a local the inventory can see).
  run eval 'OWNER_REPORT_ARMED=0; pause_running later; owner_inventory() { kill -TERM "$hook_pid"; /bin/sleep 0.3; notify "- inventory ran"; }; srv_instances() { return 1; }; sweep_new_running'
  [ "$status" -ne 0 ]
  grep -q -- "- inventory ran" "$PROMOTE_DIR/notify.md"
  grep -q -- "- stopped for the owner" "$PROMOTE_DIR/notify.md"
  [ "$(journal_get .phase)" = needs_owner ]
}
