#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers

# epic-dispatch.sh --approve: ARB-epic's Stage 3 record (docs/designs/
# 2026-12-03-arb-epic.md). After the critic approves a commit the plan check
# passed, the commit is pinned in the epic's trusted repo, the generation's
# approval is written once, and state.json points at it.
setup() {
  arb_setup
  WS="$T/ws"
  WORK="$WS/work"
  mkdir -p "$WS" "$T/home"
  export HOME="$T/home"
  export ARB_TRUSTED_ROOT="$T/trusted"
  git init -q -b main "$WORK"
  printf 'module example.com/m\n\ngo 1.25\n' > "$WORK/go.mod"
  mkdir -p "$WORK/domain/thing"
  printf 'package thing\n\ntype Existing struct{}\n' > "$WORK/domain/thing/thing.go"
  git -C "$WORK" add -A
  git -C "$WORK" commit -q -m base
  BASE="$(git -C "$WORK" rev-parse HEAD)"
  EPIC=ep
  D="$WORK/docs/slices/$EPIC"
  mkdir -p "$D"
  plan S01 '[]' 'adapter/runner/' Registry
  plan S02 '[S01]' 'adapter/runner/' Dispatcher
  index S01 S02
  commit kickoff
  TARGET=epic/x
  SCOPE='adapter/,cmd/'
  ER="$ARB_TRUSTED_ROOT/epics/ep"
}

plan() {
  local test="Test$4_Root"
  {
    printf -- '---\nslice: %s\ndepends_on: %s\nroot_test: adapter/runner:%s\nentry_point: %s\n' "$1" "$2" "$test" "$4"
    [ -z "${CONTRACT:-}" ] || printf 'contract: %s\n' "$CONTRACT"
    printf 'scope_paths: [%s, docs/slices/%s/%s.md]\nproduces: [%s]\nconsumes: []\n---\n\n# Slice %s\n\n' "$3" "$EPIC" "$1" "$4" "$1"
    printf '## Task 1: build it\n- [ ] write adapter/runner:%s driving %s\n- [ ] make it pass\n' "$test" "$4"
    [ -z "${5:-}" ] || printf '%s\n' "$5"
  } > "$D/$1.md"
}
index() { jq -nc --arg e "$EPIC" '{epic: $e, slices: $ARGS.positional}' --args "$@" > "$D/index.json"; }
commit() { git -C "$WORK" add -A; git -C "$WORK" commit -q -m "$1"; HEAD_SHA="$(git -C "$WORK" rev-parse HEAD)"; }

init_obj() {
  jq -nc --arg w "$WORK" --arg ws "$WS" --arg b "$BASE" --arg t "$TARGET" --arg run "${RUN_ID:-run-0001}" \
    '{work_dir:$w, workspace:$ws, base_sha:$b, target:$t, branch:"arb/ep-kickoff", run_id:$run,
      repo_url:"file:///nonexistent.git"}'
}

# check: runs epic-plans.sh on HEAD; CHECK holds its output.
check() {
  run_lib epic-plans.sh "$(jq -nc --argjson i "$(init_obj)" '{init: $i}')" --init-key init --epic "$EPIC" \
    --epic-scope "$SCOPE" --final-target main
  [ "$status" -eq 0 ]
  CHECK="$output"
}

# snap [verdict]: the approve node's snapshot: init, the check node's output
# and the judge-verdict node's output.
snap() {
  jq -nc --argjson i "$(init_obj)" --argjson c "$CHECK" --arg v "${1:-approve}" \
    '{init: $i, check: $c, verdict: (if $v == "approve" then {verdict: "approve", must_fix_count: 0, must_fix: []}
       else {verdict: $v, must_fix_count: 1, must_fix: [{title: "x", file: "", detail: ""}]} end)}'
}

approve() { run_lib epic-dispatch.sh "$(snap "${V:-approve}")" --approve --init-key init --epic "$EPIC" \
  --check-key check --verdict-key verdict --judge-family gpt "$@"; }

erepo() { git -C "$ER/repo" "$@"; }

# --- success ---------------------------------------------------------------

@test "an approved check: the commit is pinned, g1 written once, state points at it" {
  check
  approve
  [ "$status" -eq 0 ]
  [ "$(j .approved)" = true ]
  [ "$(j .generation)" = 1 ]
  [ "$(j .commit)" = "$HEAD_SHA" ]
  [ "$(erepo rev-parse refs/arb/plans/g1)" = "$HEAD_SHA" ]
  erepo cat-file -e "$HEAD_SHA:docs/slices/ep/S01.md"
  G="$ER/plans/g1.json"
  [ "$(jq -r .commit "$G")" = "$HEAD_SHA" ]
  [ "$(jq -r .generation "$G")" = 1 ]
  [ "$(jq -r .epic_branch "$G")" = epic/x ]
  [ "$(jq -r .judge_family "$G")" = gpt ]
  [ "$(jq -r '.slices[0].plan_sha256' "$G")" = "$(git -C "$WORK" show "HEAD:docs/slices/ep/S01.md" | sha256sum | cut -d' ' -f1)" ]
  S="$ER/state.json"
  [ "$(jq -r .generation "$S")" = 1 ]
  [ "$(jq -r .approval "$S")" = plans/g1.json ]
  [ "$(jq -r '.slices.S01.status' "$S")" = pending ]
  [ "$(jq -r '.slices.S02.status' "$S")" = pending ]
  [ "$(jq -r '.slices.S01.attempt' "$S")" = 0 ]
  [ "$(jq -c .consumed "$S")" = '[]' ]
}

@test "approving the same commit again adopts the record and changes nothing" {
  check
  approve
  cp "$ER/state.json" "$T/s1"; cp "$ER/plans/g1.json" "$T/g1"
  approve
  [ "$status" -eq 0 ]
  [ "$(j .adopted)" = true ]
  cmp "$ER/state.json" "$T/s1"
  cmp "$ER/plans/g1.json" "$T/g1"
}

@test "halted, blocked and contract slices start in those states" {
  plan S01 '[]' 'adapter/runner/' Registry 'GAP: undecided'
  CONTRACT=true plan S03 '[]' 'adapter/runner/' Three
  index S01 S02 S03
  commit statuses
  check
  approve
  [ "$status" -eq 0 ]
  S="$ER/state.json"
  [ "$(jq -r '[.slices.S01.status, .slices.S02.status, .slices.S03.status] | join(",")' "$S")" = halted,blocked,contract ]
}

@test "a replanned generation is approved as g2, keeping merged slices and consumed ids" {
  check
  approve
  jq '.generation = 2 | .approval = null | .slices.S01.status = "merged" | .slices.S01.attempt = 1
      | .consumed = [{id: "r1", result: "applied"}]' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  plan S02 '[S01]' 'adapter/runner/' Dispatcher 'More detail.'
  commit revised
  check
  approve
  [ "$status" -eq 0 ]
  [ "$(j .generation)" = 2 ]
  [ "$(erepo rev-parse refs/arb/plans/g2)" = "$HEAD_SHA" ]
  [ -f "$ER/plans/g1.json" ]
  S="$ER/state.json"
  [ "$(jq -r .approval "$S")" = plans/g2.json ]
  [ "$(jq -r '.slices.S01.status' "$S")" = merged ]
  [ "$(jq -r '.slices.S01.attempt' "$S")" = 1 ]
  [ "$(jq -r '.slices.S02.status' "$S")" = pending ]
  [ "$(jq -r '.consumed[0].id' "$S")" = r1 ]
}

# --- refusals ----------------------------------------------------------------

@test "a different commit after an approval is refused, nothing changed" {
  check
  approve
  cp "$ER/state.json" "$T/s1"
  plan S02 '[S01]' 'adapter/runner/' Dispatcher 'More.'
  commit later
  check
  approve
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"already approved"* ]]
  cmp "$ER/state.json" "$T/s1"
  [ ! -e "$ER/plans/g2.json" ]
}

@test "a verdict that is not approve is refused as bad input" {
  check
  for v in changes invalid; do
    V=$v approve
    [ "$status" -eq 2 ]
    [ ! -e "$ER/state.json" ]
  done
}

@test "a check that did not pass, or has no record in this run, is refused" {
  plan S01 '[]' 'adapter/runner/' Registry
  sed -i 's/^slice: S01$/slice: S09/' "$D/S01.md"
  commit bad
  check
  approve
  [ "$status" -eq 1 ]
  [ ! -e "$ER/state.json" ]
  git -C "$WORK" reset -q --hard HEAD~1
  HEAD_SHA="$(git -C "$WORK" rev-parse HEAD)"
  check
  RUN_ID=run-0002 approve
  [ "$status" -eq 1 ]
  [ ! -e "$ER/state.json" ]
}

@test "a forged check output naming another commit is refused" {
  check
  REAL="$CHECK"
  CHECK="$(printf '%s' "$REAL" | jq -c --arg c "$BASE" '.commit = $c')"
  approve
  [ "$status" -eq 1 ]
  [ ! -e "$ER/state.json" ]
}

@test "a check output forged to pass is refused by the trusted record" {
  # A scope reject: the record lists the slices, so only its verdict refuses it.
  plan S01 '[]' 'other/' Registry
  commit bad
  check
  [ "$(printf '%s' "$CHECK" | jq -r .verdict)" = reject ]
  CHECK="$(printf '%s' "$CHECK" | jq -c '.verdict = "pass"')"
  approve
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"not a pass"* ]]
  [ ! -e "$ER/state.json" ]
}

@test "an existing pin at another commit is never moved" {
  check
  mkdir -p "$ER"
  git init -q --bare "$ER/repo"
  git -C "$ER/repo" fetch -q "$WORK" "+$BASE:refs/arb/plans/g1"
  approve
  [ "$status" -eq 1 ]
  [ "$(erepo rev-parse refs/arb/plans/g1)" = "$BASE" ]
  [ ! -e "$ER/state.json" ]
}

@test "an existing g1.json that differs is never overwritten" {
  check
  mkdir -p "$ER/plans"
  printf '{"generation":1,"commit":"x"}\n' > "$ER/plans/g1.json"
  approve
  [ "$status" -eq 1 ]
  [ "$(jq -r .commit "$ER/plans/g1.json")" = x ]
  [ ! -e "$ER/state.json" ]
}

@test "while the maintenance flag exists it defers, writing nothing" {
  check
  mkdir -p "$HOME/.arbitron"
  : > "$HOME/.arbitron/maintenance"
  approve
  [ "$status" -eq 3 ]
  [ ! -e "$ER/state.json" ]
  [ ! -e "$ER/repo" ]
}

@test "a held state lock is epic_busy, writing nothing" {
  check
  mkdir -p "$ER"
  exec 8>"$ER/state.lock"
  flock 8
  ARB_STATE_LOCK_WAIT=1 approve
  exec 8>&-
  [ "$status" -eq 1 ]
  [[ "$stderr" == *epic_busy* ]]
  [ ! -e "$ER/state.json" ]
}

@test "an unreadable state.json is refused, never replaced" {
  check
  mkdir -p "$ER"
  printf 'not json' > "$ER/state.json"
  approve
  [ "$status" -eq 1 ]
  [ "$(cat "$ER/state.json")" = 'not json' ]
}

# --- arguments ---------------------------------------------------------------

@test "flags are required, given once, and well formed" {
  check
  S="$(snap)"
  for args in "--init-key init --epic ep --check-key check --verdict-key verdict --judge-family gpt" \
              "--approve --epic ep --check-key check --verdict-key verdict --judge-family gpt" \
              "--approve --init-key init --check-key check --verdict-key verdict --judge-family gpt" \
              "--approve --init-key init --epic ep --verdict-key verdict --judge-family gpt" \
              "--approve --init-key init --epic ep --check-key check --judge-family gpt" \
              "--approve --init-key init --epic ep --check-key check --verdict-key verdict" \
              "--approve --init-key init --epic EP --check-key check --verdict-key verdict --judge-family gpt" \
              "--approve --init-key init --epic ep --check-key check --verdict-key verdict --judge-family GPT!" \
              "--approve --init-key init --epic ep --epic ep --check-key check --verdict-key verdict --judge-family gpt" \
              "--approve --init-key init --epic ep --check-key check --verdict-key verdict --judge-family gpt --bogus"; do
    # shellcheck disable=SC2086
    run_lib epic-dispatch.sh "$S" $args
    [ "$status" -eq 2 ]
    [ -z "$output" ]
  done
}
