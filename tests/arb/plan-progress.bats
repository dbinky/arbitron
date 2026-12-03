#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers

# A work repo whose plan lives at docs/slices/S01.md. The approved record is
# written from the committed plan (approve_plan), with plan_file pointing at it.
setup() {
  arb_setup
  WS="$T/ws"
  WORK="$WS/work"
  mkdir -p "$WS"
  export ARB_TRUSTED_ROOT="$T/trusted"
  git init -q -b main "$WORK"
  printf 'module example.com/m\n\ngo 1.25\n' > "$WORK/go.mod"
  git -C "$WORK" add -A
  git -C "$WORK" commit -q -m base
  BASE="$(git -C "$WORK" rev-parse HEAD)"
  PLAN="$WORK/docs/slices/S01.md"
  mkdir -p "$(dirname "$PLAN")"
  cat > "$PLAN" <<'EOF'
---
slice: S01-registry
root_test: adapter/runner:TestRegistry_Root
scope_paths: [adapter/runner/]
produces: [RunnerRegistry]
consumes: []
---

# Slice S01

Intro prose with a stray box outside any task:
- [ ] not a task step

## Task 1: registry type

- [ ] Write the failing test
- [ ] Make it pass

## Task 2: wire it

- [ ] Wire the registry at the root
- [n/a] Optional dashboard step

### Notes

- [ ] a box under a non-task heading does not count
EOF
  git -C "$WORK" add -A
  git -C "$WORK" commit -q -m plan
  PH="$(approve_plan "$PLAN" "$BASE" "$(jq -nc --arg p "$PLAN" '{plan_file:$p}')")"
}

snap() {
  jq -nc --arg w "$WORK" --arg ws "$WS" --arg b "$BASE" --arg ph "${PH_OVERRIDE:-$PH}" \
    '{init: {work_dir:$w, workspace:$ws, base_sha:$b, target:"main", branch:"arb/x", run_id:"run-0001",
             repo_url:"file:///nonexistent.git"},
      slice: {plan_sha256:$ph}}'
}

progress() { run_lib plan-progress.sh "$(snap | jq -c "${1:-.}")" --init-key init --slice-key slice; }

# tick <task-step-text>: mark the step whose text matches as done, and commit.
tick() {
  sed -i "s/^- \[ \] $1\$/- [x] $1/" "$PLAN"
  git -C "$WORK" commit -q -am "tick $1"
}

# --- success ---------------------------------------------------------------

@test "a fresh plan: the first task is next, nothing complete" {
  progress
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = ok ]
  [ "$(j .plan_file)" = docs/slices/S01.md ]
  [ "$(j '.tasks | length')" = 2 ]
  [ "$(j '.tasks[0] | "\(.index) \(.title) \(.done)/\(.total)"')" = "1 Task 1: registry type 0/2" ]
  [ "$(j '.tasks[1] | "\(.done)/\(.total)"')" = "1/2" ]
  [ "$(j .next_task.index)" = 1 ]
  [ "$(j .next_task.title)" = "Task 1: registry type" ]
  [ "$(j .remaining)" = 2 ]
  [ "$(j .done_steps)" = 1 ]
  [ "$(j .complete)" = false ]
  [ "$(j .head_sha)" = "$(git -C "$WORK" rev-parse HEAD)" ]
}

@test "ticking task 1 moves next to task 2; ticking task 2 completes the plan" {
  tick "Write the failing test"
  tick "Make it pass"
  progress
  [ "$(j .next_task.index)" = 2 ]
  [ "$(j .remaining)" = 1 ]
  tick "Wire the registry at the root"
  progress
  [ "$(j .verdict)" = ok ]
  [ "$(j .next_task)" = null ]
  [ "$(j .remaining)" = 0 ]
  [ "$(j .done_steps)" = 4 ]
  [ "$(j .complete)" = true ]
}

@test "[X] counts as done, and an approved [n/a] step counts as done" {
  sed -i 's/^- \[ \] Write the failing test$/- [X] Write the failing test/; s/^- \[ \] Make it pass$/- [x] Make it pass/' "$PLAN"
  git -C "$WORK" commit -q -am tick
  progress
  [ "$(j .verdict)" = ok ]
  [ "$(j '.tasks[0].done')" = 2 ]
  [ "$(j '.tasks[1].done')" = 1 ]
  [ "$(j .next_task.index)" = 2 ]
}

# --- edge cases ------------------------------------------------------------

@test "unticking a step is allowed and reopens its task" {
  tick "Write the failing test"
  tick "Make it pass"
  sed -i 's/^- \[x\] Make it pass$/- [ ] Make it pass/' "$PLAN"
  git -C "$WORK" commit -q -am untick
  progress
  [ "$(j .verdict)" = ok ]
  [ "$(j .next_task.index)" = 1 ]
}

@test "uncommitted ticks are not seen: only HEAD counts" {
  sed -i 's/^- \[ \] Write the failing test$/- [x] Write the failing test/' "$PLAN"
  progress
  [ "$(j .verdict)" = ok ]
  [ "$(j '.tasks[0].done')" = 0 ]
}

@test "boxes outside a task and under a non-task heading are ignored" {
  progress
  [ "$(j '[.tasks[].total] | add')" = 4 ]
}

@test "an indented or star bullet step counts like slice-check counts it" {
  cat >> "$PLAN" <<'EOF'

## Task 3: more

  * [ ] indented star step
EOF
  # The plan text changed, so it is approved again as the new record.
  git -C "$WORK" commit -q -am more
  PH="$(approve_plan "$PLAN" "$BASE" "$(jq -nc --arg p "$PLAN" '{plan_file:$p}')")"
  progress
  [ "$(j '.tasks[2].total')" = 1 ]
  [ "$(j .remaining)" = 3 ]
}

# --- failure: the plan was edited beyond its boxes -------------------------

@test "a reworded step is edited, with the first differing line" {
  sed -i 's/^- \[ \] Make it pass$/- [x] Make it pass quickly/' "$PLAN"
  git -C "$WORK" commit -q -am reword
  progress
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = edited ]
  [ "$(j .complete)" = false ]
  [ "$(j .next_task)" = null ]
  [ "$(j .done_steps)" = null ]
  [ "$(j .detail.approved)" = "- [ ] Make it pass" ]
  [ "$(j .detail.head)" = "- [x] Make it pass quickly" ]
  [ "$(j .detail.reason)" = "only the box of a step may change" ]
  [ "$(j .detail.line)" = "$(grep -n 'Make it pass' "$PLAN" | cut -d: -f1)" ]
}

@test "a removed step is edited (a doer cannot finish a task by deleting it)" {
  sed -i '/^- \[ \] Make it pass$/d' "$PLAN"
  git -C "$WORK" commit -q -am drop
  progress
  [ "$(j .verdict)" = edited ]
}

@test "a removed whole task is edited" {
  sed -i '/^## Task 2/,$d' "$PLAN"
  git -C "$WORK" commit -q -am drop
  progress
  [ "$(j .verdict)" = edited ]
  [ "$(j .detail.head)" = "<end of file>" ]
}

@test "a changed front matter is edited" {
  sed -i 's/^scope_paths: \[adapter\/runner\/\]$/scope_paths: [adapter\/]/' "$PLAN"
  git -C "$WORK" commit -q -am scope
  progress
  [ "$(j .verdict)" = edited ]
}

@test "a box turned into something slice-check calls malformed is edited" {
  sed -i 's/^- \[ \] Make it pass$/- [-] Make it pass/' "$PLAN"
  git -C "$WORK" commit -q -am bad
  progress
  [ "$(j .verdict)" = edited ]
}

@test "an open step cannot be skipped as n/a (skipping every step never completes a slice)" {
  sed -i 's/^- \[ \] \(Write the failing test\|Make it pass\|Wire the registry at the root\)$/- [n\/a] \1/' "$PLAN"
  git -C "$WORK" commit -q -am skip
  progress
  [ "$(j .verdict)" = edited ]
  [ "$(j .complete)" = false ]
  [[ "$(j .detail.reason)" == *"cannot be skipped"* ]]
}

@test "an approved n/a step stays n/a" {
  sed -i 's/^- \[n\/a\] Optional dashboard step$/- [ ] Optional dashboard step/' "$PLAN"
  git -C "$WORK" commit -q -am reopen
  progress
  [ "$(j .verdict)" = edited ]
  [ "$(j .detail.reason)" = "an approved n/a step stays n/a" ]
}

@test "a box outside a task is not a step: ticking it is edited" {
  sed -i 's/^- \[ \] not a task step$/- [x] not a task step/' "$PLAN"
  git -C "$WORK" commit -q -am prose
  progress
  [ "$(j .verdict)" = edited ]
  sed -i 's/^- \[x\] not a task step$/- [ ] not a task step/; s/^- \[ \] a box under a non-task heading does not count$/- [x] a box under a non-task heading does not count/' "$PLAN"
  git -C "$WORK" commit -q -am notes
  progress
  [ "$(j .verdict)" = edited ]
}

@test "a task-shaped line inside the front matter is neither a task nor a step" {
  cat > "$PLAN" <<'EOF'
---
slice: S01-registry
## Task 0: hidden
- [ ] hidden step
---

## Task 1: real

- [ ] real step
EOF
  git -C "$WORK" commit -q -am fm
  PH="$(approve_plan "$PLAN" "$BASE" "$(jq -nc --arg p "$PLAN" '{plan_file:$p}')")"
  progress
  [ "$(j '.tasks | length')" = 1 ]
  [ "$(j '.tasks[0].title')" = "Task 1: real" ]
  sed -i 's/^- \[ \] hidden step$/- [x] hidden step/' "$PLAN"
  git -C "$WORK" commit -q -am tickfm
  progress
  [ "$(j .verdict)" = edited ]
}

@test "a dropped final newline is edited" {
  printf '%s' "$(cat "$PLAN")" > "$PLAN"
  git -C "$WORK" commit -q -am nonl
  progress
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = edited ]
  [ "$(j .detail.line)" = null ]
  [ "$(j .detail.reason)" = "the final newline changed" ]
}

@test "an added line is edited" {
  printf -- '- [x] an extra step\n' >> "$PLAN"
  git -C "$WORK" commit -q -am add
  progress
  [ "$(j .verdict)" = edited ]
  [ "$(j .detail.reason)" = "a line was added" ]
}

@test "a numeric-looking line compares as text: 001 -> 1 is edited" {
  printf '\n001\n' >> "$PLAN"
  git -C "$WORK" commit -q -am num
  PH="$(approve_plan "$PLAN" "$BASE" "$(jq -nc --arg p "$PLAN" '{plan_file:$p}')")"
  sed -i 's/^001$/1/' "$PLAN"
  git -C "$WORK" commit -q -am num2
  progress
  [ "$(j .verdict)" = edited ]
  [ "$(j .detail.approved)" = 001 ]
  [ "$(j .detail.head)" = 1 ]
}

@test "a blank line replaced by text, and text by a blank line: exact detail fields" {
  sed -i '0,/^$/s//filled/' "$PLAN"
  git -C "$WORK" commit -q -am fill
  progress
  [ "$(j .verdict)" = edited ]
  [ "$(j .detail.approved)" = "" ]
  [ "$(j .detail.head)" = filled ]
  [ "$(j .detail.reason)" = "only step boxes may change" ]
  git -C "$WORK" reset -q --hard HEAD~1
  sed -i 's/^# Slice S01$//' "$PLAN"
  git -C "$WORK" commit -q -am blank
  progress
  [ "$(j .detail.approved)" = "# Slice S01" ]
  [ "$(j .detail.head)" = "" ]
  [ "$(j .detail.reason)" = "only step boxes may change" ]
}

# --- --since / --task: step transitions from an accepted commit ----------

since() { run_lib plan-progress.sh "$(snap)" --init-key init --slice-key slice --since "$1" ${2:+--task "$2"}; }

@test "a pass ticking a step of its own task: newly_done_in_task 1, nothing elsewhere" {
  local acc; acc="$(git -C "$WORK" rev-parse HEAD)"
  tick "Write the failing test"
  since "$acc" 1
  [ "$status" -eq 0 ]
  [ "$(j '.delta | "\(.newly_done) \(.newly_done_in_task) \(.newly_done_elsewhere) \(.reopened)"')" = "1 1 0 0" ]
  [ "$(j .delta.since)" = "$acc" ]
  [ "$(j .delta.task)" = 1 ]
}

@test "ticking a later task's step counts elsewhere, not in the task" {
  local acc; acc="$(git -C "$WORK" rev-parse HEAD)"
  tick "Wire the registry at the root"
  since "$acc" 1
  [ "$(j '.delta | "\(.newly_done_in_task) \(.newly_done_elsewhere)"')" = "0 1" ]
}

@test "reopening a step is counted even when another is ticked" {
  tick "Write the failing test"
  local acc; acc="$(git -C "$WORK" rev-parse HEAD)"
  sed -i 's/^- \[x\] Write the failing test$/- [ ] Write the failing test/; s/^- \[ \] Make it pass$/- [x] Make it pass/' "$PLAN"
  git -C "$WORK" commit -q -am swap
  since "$acc" 1
  [ "$(j '.delta | "\(.newly_done_in_task) \(.reopened)"')" = "1 1" ]
}

@test "no change since the accepted commit: all zero (a harden pass must keep it so)" {
  tick "Write the failing test"
  local acc; acc="$(git -C "$WORK" rev-parse HEAD)"
  commit_file "$WORK" other.txt x
  since "$acc"
  [ "$(j '.delta | "\(.newly_done) \(.reopened) \(.task) \(.newly_done_in_task)"')" = "0 0 null null" ]
}

@test "without --since there is no delta" {
  progress
  [ "$(j .delta)" = null ]
}

@test "--since that is not an ancestor of HEAD is exit 1" {
  local acc; acc="$(git -C "$WORK" rev-parse HEAD)"
  git -C "$WORK" checkout -q -b side
  commit_file "$WORK" side.txt s
  local side; side="$(git -C "$WORK" rev-parse HEAD)"
  git -C "$WORK" checkout -q -
  tick "Write the failing test"
  since "$side" 1
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"not an ancestor"* ]]
  since "$acc" 1
  [ "$status" -eq 0 ]
}

@test "--since a commit whose plan is not the approved plan is exit 1" {
  sed -i 's/^- \[ \] Make it pass$/- [ ] Make it pass now/' "$PLAN"
  git -C "$WORK" commit -q -am reword
  local bad; bad="$(git -C "$WORK" rev-parse HEAD)"
  sed -i 's/^- \[ \] Make it pass now$/- [ ] Make it pass/' "$PLAN"
  git -C "$WORK" commit -q -am restore
  since "$bad" 1
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"not the approved plan"* ]]
}

@test "delta: in order, plan blob and other files" {
  local acc; acc="$(git -C "$WORK" rev-parse HEAD)"
  tick "Write the failing test"
  since "$acc" 1
  [ "$(j '.delta | "\(.in_order) \(.plan_blob_changed) \(.other_files_changed)"')" = "true true 0" ]
  commit_file "$WORK" code.go 'package m'
  since "$acc" 1
  [ "$(j .delta.other_files_changed)" = 1 ]
}

@test "delta: a changed path holding a newline is refused, never counted as two" {
  local acc; acc="$(git -C "$WORK" rev-parse HEAD)"
  commit_file "$WORK" "$(printf 'a\nb.txt')" x
  since "$acc"
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"control character"* ]]
}

@test "delta: ticking the second open step before the first is out of order" {
  local acc; acc="$(git -C "$WORK" rev-parse HEAD)"
  tick "Make it pass"
  since "$acc" 1
  [ "$(j '.delta | "\(.newly_done_in_task) \(.in_order)"')" = "1 false" ]
}

@test "delta: box_edits_outside_task counts a case flip in another task, not the task's own ticks" {
  tick "Write the failing test"
  local acc; acc="$(git -C "$WORK" rev-parse HEAD)"
  sed -i 's/^- \[ \] Wire the registry at the root$/- [x] Wire the registry at the root/' "$PLAN"
  git -C "$WORK" commit -q -am other
  since "$acc" 2
  [ "$(j '.delta | "\(.newly_done_in_task) \(.box_edits_outside_task)"')" = "1 0" ]
  sed -i 's/^- \[x\] Write the failing test$/- [X] Write the failing test/' "$PLAN"
  git -C "$WORK" commit -q -am flip
  since "$acc" 2
  [ "$(j '.delta | "\(.newly_done_in_task) \(.reopened) \(.newly_done_elsewhere) \(.box_edits_outside_task)"')" = "1 0 0 1" ]
  since "$acc"
  [ "$(j .delta.box_edits_outside_task)" = null ]
}

@test "delta: [x] to [X] changes the plan blob but no count" {
  tick "Write the failing test"
  local acc; acc="$(git -C "$WORK" rev-parse HEAD)"
  sed -i 's/^- \[x\] Write the failing test$/- [X] Write the failing test/' "$PLAN"
  git -C "$WORK" commit -q -am case
  since "$acc"
  [ "$(j '.delta | "\(.newly_done) \(.reopened) \(.plan_blob_changed) \(.in_order)"')" = "0 0 true null" ]
}

@test "empty --since or --task values are bad input, never read as omitted" {
  run_lib plan-progress.sh "$(snap)" --init-key init --slice-key slice --since ''
  [ "$status" -eq 2 ]
  run_lib plan-progress.sh "$(snap)" --init-key init --slice-key slice --since "$(git -C "$WORK" rev-parse HEAD)" --task ''
  [ "$status" -eq 2 ]
  run_lib plan-progress.sh "$(snap)" --init-key init --slice-key slice --since "$(printf 'x\n%s' "$(git -C "$WORK" rev-parse HEAD)")"
  [ "$status" -eq 2 ]
}

@test "--since and --task are validated" {
  since nothex 1
  [ "$status" -eq 2 ]
  since "$(git -C "$WORK" rev-parse HEAD)" 0
  [ "$status" -eq 2 ]
  run_lib plan-progress.sh "$(snap)" --init-key init --slice-key slice --task 1
  [ "$status" -eq 2 ]
}

# --- error: trusted state missing or unsafe --------------------------------

@test "no approved plan record: exit 1, nothing printed" {
  PH_OVERRIDE=0000000000000000000000000000000000000000000000000000000000000000 progress
  [ "$status" -eq 1 ]
  [ -z "$output" ]
  [[ "$stderr" == *"no slice-check record"* ]]
}

@test "a rejected plan record is not trusted" {
  local r="$ARB_TRUSTED_ROOT/evidence/run-0001/plan/$PH.json"
  jq '.verdict = "reject"' "$r" > "$r.new" && mv "$r.new" "$r"
  progress
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"was not approved"* ]]
}

@test "a plan outside the work tree is refused" {
  local r="$ARB_TRUSTED_ROOT/evidence/run-0001/plan/$PH.json"
  jq --arg p "$T/elsewhere.md" '.plan_file = $p' "$r" > "$r.new" && mv "$r.new" "$r"
  progress
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"not inside the work tree"* ]]
}

@test "a plan missing at HEAD is refused" {
  git -C "$WORK" rm -q "$PLAN"
  git -C "$WORK" commit -q -m gone
  progress
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"missing at HEAD"* ]]
}

@test "the plan's work-tree copy is never read: a doctored file under HEAD's name does not count" {
  # A committed tick, then the file is replaced in the work tree only.
  tick "Write the failing test"
  printf 'garbage\n' > "$PLAN"
  progress
  [ "$(j .verdict)" = ok ]
  [ "$(j '.tasks[0].done')" = 1 ]
}

@test "a plan that is a symlink at HEAD is refused" {
  local d; d="$(cat "$PLAN")"
  git -C "$WORK" rm -q "$PLAN"
  printf '%s\n' "$d" > "$WORK/real.md"
  mkdir -p "$(dirname "$PLAN")"
  ln -s ../../real.md "$PLAN"
  git -C "$WORK" add -A
  git -C "$WORK" commit -q -m link
  progress
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"not a regular file"* ]]
}

@test "a plan holding a NUL byte at HEAD is refused" {
  printf 'x\000y\n' >> "$PLAN"
  git -C "$WORK" commit -q -am nul
  progress
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"NUL"* ]]
}

@test "a recorded plan path with a control character is refused" {
  local r="$ARB_TRUSTED_ROOT/evidence/run-0001/plan/$PH.json"
  jq '.plan_file += "\n"' "$r" > "$r.new" && mv "$r.new" "$r"
  progress
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"not a plain string"* ]]
}

@test "an approved copy over 2 MiB is refused" {
  local d="$ARB_TRUSTED_ROOT/evidence/run-0001/plan"
  head -c 2097153 /dev/zero | tr '\000' 'a' > "$T/big.md"
  local h; h="$(sha256_of "$T/big.md")"
  cp "$T/big.md" "$d/$h.md"
  jq --arg h "$h" '.plan_sha256 = $h' "$d/$PH.json" > "$d/$h.json"
  PH_OVERRIDE="$h" progress
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"over 2 MiB"* ]]
}

@test "a multi-line plan_sha256 holding one valid line is refused" {
  progress ".slice.plan_sha256 = \"x\\n$PH\""
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"names no plan_sha256"* ]]
}

@test "the recorded path is literal: ':plan.md' never reads 'plan.md'" {
  cp "$PLAN" "$WORK/:plan.md"
  cp "$PLAN" "$WORK/plan.md"
  git -C "$WORK" add -A
  git -C "$WORK" commit -q -m colon
  PH="$(approve_plan "$WORK/:plan.md" "$BASE" "$(jq -nc --arg p "$WORK/:plan.md" '{plan_file:$p}')")"
  # Ticks committed only to plan.md must not count.
  sed -i 's/^- \[ \] \(Write the failing test\|Make it pass\|Wire the registry at the root\)$/- [x] \1/' "$WORK/plan.md"
  git -C "$WORK" commit -q -am tick
  progress
  [ "$(j .verdict)" = ok ]
  [ "$(j .complete)" = false ]
  [ "$(j .plan_file)" = ":plan.md" ]
  git -C "$WORK" rm -q -- "$WORK/:plan.md"
  git -C "$WORK" commit -q -m gone
  progress
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"missing at HEAD"* ]]
}

@test "a glob-like recorded path names only itself" {
  mkdir -p "$WORK/p"
  cp "$PLAN" "$WORK/p/a.md"
  cp "$PLAN" "$WORK/p/*.md"
  git -C "$WORK" add -A
  git -C "$WORK" commit -q -m glob
  PH="$(approve_plan "$WORK/p/*.md" "$BASE" "$(jq -nc --arg p "$WORK/p/*.md" '{plan_file:$p}')")"
  progress
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = ok ]
}

@test "a plan_sha256 with a trailing newline or an escaped NUL is refused" {
  progress ".slice.plan_sha256 = \"$PH\\n\""
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"names no plan_sha256"* ]]
  progress ".slice.plan_sha256 = \"$PH\\u0000\""
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"names no plan_sha256"* ]]
  progress ".slice.plan_sha256 = \"$(printf '%s' "$PH" | tr a-f A-F)\""
  [ "$status" -eq 1 ]
}

@test "a work_dir holding a percent sign is refused (file:// URLs are percent-decoded)" {
  progress '.init.work_dir += "%2e"'
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"holds a '%'"* ]]
}

@test "init output missing is refused" {
  progress 'del(.init)'
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"no init output"* ]]
}

# --- bad input ---------------------------------------------------------------

@test "flags are required and unknown flags are rejected" {
  run --separate-stderr sh "$LIB/plan-progress.sh" --init-key init < /dev/null
  [ "$status" -eq 2 ]
  [[ "$stderr" == *"--slice-key not given"* ]]
  run --separate-stderr sh "$LIB/plan-progress.sh" --init-key init --slice-key slice --bogus < /dev/null
  [ "$status" -eq 2 ]
}

@test "stdin that is not exactly one JSON object is bad input" {
  run_lib plan-progress.sh '[1]' --init-key init --slice-key slice
  [ "$status" -eq 2 ]
  run_lib plan-progress.sh '{} {}' --init-key init --slice-key slice
  [ "$status" -eq 2 ]
  [ -z "$output" ]
}
