#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers

setup() {
  arb_setup
  WS="$T/ws"
  mkdir -p "$WS"
}

# mark <task> <outcome> [failure]: via stdin keys.
mark() {
  run_lib mark.sh "$(jq -nc --arg ws "$WS" --arg t "$1" --arg o "$2" --arg f "${3:-}" \
    '{workspace:$ws, task:$t, outcome:$o} + (if $f == "" then {} else {failure:$f} end)')"
}

state() { jq -r "$1" "$WS/arb/marks.json"; }

# --- Happy path

@test "a first progress pass continues with the default doer" {
  mark T1 progress
  [ "$status" -eq 0 ]
  [ "$(j '[.task, .action, .doer, .strikes, .pass, .rescue] | map(tostring) | join(" ")')" = "T1 continue default 0 1 false" ]
}

@test "state is kept per task in <workspace>/arb/marks.json" {
  mark T1 progress
  mark T2 void
  [ "$(state '.tasks.T1.passes')" = 1 ]
  [ "$(state '.tasks.T2.strikes')" = 1 ]
}

@test "one strike retries with the default doer" {
  mark T1 void
  [ "$(j .action)" = retry ]
  [ "$(j .doer)" = default ]
  [ "$(j .strikes)" = 1 ]
}

@test "two strikes move the task to the rescue doer" {
  mark T1 void
  mark T1 gate_fail
  [ "$(j .action)" = rescue ]
  [ "$(j .doer)" = rescue ]
  [ "$(j .rescue)" = true ]
  [ "$(j .strikes)" = 2 ]
}

@test "strikes are cumulative: a progress pass between them does not reset" {
  mark T1 void
  mark T1 progress
  mark T1 gate_fail
  [ "$(j .action)" = rescue ]
}

@test "rescue is sticky: later progress stays on the rescue doer" {
  mark T1 void
  mark T1 void
  mark T1 progress
  [ "$(j .action)" = rescue ]
  [ "$(j .doer)" = rescue ]
}

@test "done closes the task" {
  mark T1 progress
  mark T1 done
  [ "$(j .action)" = done ]
  [ "$(j .status)" = done ]
  [ "$(state '.tasks.T1.status')" = done ]
}

@test "strikes on one task never move another task to rescue" {
  mark T1 void
  mark T1 void
  mark T2 void
  [ "$(j .action)" = retry ]
  [ "$(j .tasks_in_rescue)" = 1 ]
}

# --- Repeat failure (§10): the same failure twice after a fix stops

@test "the same failure on the rescue pass as on the last strike stops" {
  mark T1 gate_fail go-tests:TestA
  mark T1 gate_fail go-tests:TestA
  [ "$(j .action)" = rescue ]
  mark T1 gate_fail go-tests:TestA
  [ "$(j .action)" = stop ]
  [ "$(j .repeat_failure)" = true ]
  [ "$(j .status)" = stopped ]
}

@test "a different failure after the fix keeps rescuing" {
  mark T1 gate_fail a
  mark T1 gate_fail b
  mark T1 gate_fail c
  [ "$(j .action)" = rescue ]
  [ "$(j .repeat_failure)" = false ]
}

@test "the same failure twice before rescue moves to rescue, not stop" {
  mark T1 gate_fail a
  mark T1 gate_fail a
  [ "$(j .action)" = rescue ]
}

@test "failures without a signature never count as a repeat" {
  mark T1 void
  mark T1 void
  mark T1 void
  [ "$(j .action)" = rescue ]
}

# --- Terminal tasks

@test "marking a done task again is ignored and reports done" {
  mark T1 done
  mark T1 void
  [ "$status" -eq 0 ]
  [ "$(j .action)" = done ]
  [ "$(j .ignored)" = true ]
  [ "$(state '.tasks.T1.strikes')" = 0 ]
}

@test "marking a stopped task again reports stop" {
  mark T1 gate_fail a; mark T1 gate_fail a; mark T1 gate_fail a
  mark T1 progress
  [ "$(j .action)" = stop ]
  [ "$(j .ignored)" = true ]
}

# --- Flags

@test "--task, --outcome and --failure override stdin" {
  run_lib mark.sh "$(jq -nc --arg ws "$WS" '{workspace:$ws, task:"X", outcome:"done"}')" --task T9 --outcome void --failure sig
  [ "$status" -eq 0 ]
  [ "$(j .task)" = T9 ]
  [ "$(j .action)" = retry ]
  [ "$(state '.tasks.T9.last_failure')" = sig ]
}

@test "the history records each pass" {
  mark T1 void a
  mark T1 progress
  [ "$(state '.tasks.T1.history | map(.outcome) | join(",")')" = "void,progress" ]
}

# --- Errors and recovery

@test "unknown outcome exits 2" {
  mark T1 maybe
  [ "$status" -eq 2 ]
  [ -z "$output" ]
}

@test "missing workspace or task exits 2" {
  run_lib mark.sh '{"task":"T1","outcome":"void"}'
  [ "$status" -eq 2 ]
  run_lib mark.sh "$(jq -nc --arg ws "$WS" '{workspace:$ws, outcome:"void"}')"
  [ "$status" -eq 2 ]
}

@test "a relative workspace exits 2" {
  run_lib mark.sh '{"workspace":"ws","task":"T1","outcome":"void"}'
  [ "$status" -eq 2 ]
}

@test "unsafe task ids exit 2" {
  for t in '../x' 'a b' '-rf' "$(printf 'a%.0s' $(seq 1 200))"; do
    mark "$t" void
    [ "$status" -eq 2 ]
  done
}

@test "a corrupt state file exits 1 and is left untouched" {
  mkdir -p "$WS/arb"
  echo 'not json' > "$WS/arb/marks.json"
  mark T1 void
  [ "$status" -eq 1 ]
  [ "$(cat "$WS/arb/marks.json")" = 'not json' ]
}

@test "non-JSON stdin exits 2" {
  run_lib mark.sh 'x'
  [ "$status" -eq 2 ]
}

@test "stdout is one JSON object" {
  mark T1 void
  [ "$(printf '%s' "$output" | jq -s length)" = 1 ]
}
