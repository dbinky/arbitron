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
  jq -nc --argjson i "$(init_obj)" --argjson c "$CHECK" --arg v "${1:-approve}" --argjson g "${GENX:-1}" \
    '{init: $i, route: {generation: $g}, check: $c, verdict: (if $v == "approve" then {verdict: "approve", must_fix_count: 0, must_fix: []}
       else {verdict: $v, must_fix_count: 1, must_fix: [{title: "x", file: "", detail: ""}]} end)}'
}

approve() { run_lib epic-dispatch.sh "$(snap "${V:-approve}")" --approve --init-key init --epic "$EPIC" \
  --generation-key route.generation --check-key check --verdict-key verdict --judge-family gpt "$@"; }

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
      | .consumed = [{id: "r1", result: "applied"}]
      | .fences = [{slice: "S02", generation: 1, attempt: 1, slug: "ep-s02-a1", token: "arb:00000000-0000-4000-8000-0000000000aa", spawner: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee",
                    reserved: true, open: true, child: null, at: "2026-01-01T00:00:00Z", blocker: "launch_stalled", holds_possible: true}]
      | .leftovers = [{generation: 1, slice: "S03", status: "ci_failed", pr: 9}]' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  plan S02 '[S01]' 'adapter/runner/' Dispatcher 'More detail.'
  commit revised
  check
  GENX=2 approve
  [ "$status" -eq 0 ]
  # Fences and leftovers outlive the generation.
  [ "$(jq -r '[(.fences | map("\(.slice) \(.open)")), (.leftovers | map(.slice))] | flatten | join(",")' "$ER/state.json")" = "S02 true,S03" ]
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

@test "an uncommitted pin left by a stopped step is replaced, then committed" {
  check
  mkdir -p "$ER"
  git init -q --bare "$ER/repo"
  git -C "$ER/repo" fetch -q "$WORK" "+$BASE:refs/arb/plans/g1"
  approve
  [ "$status" -eq 0 ]
  [[ "$stderr" == *"replaced the uncommitted pin"* ]]
  [ "$(erepo rev-parse refs/arb/plans/g1)" = "$HEAD_SHA" ]
  [ "$(jq -r .approval "$ER/state.json")" = plans/g1.json ]
}

@test "a committed pin that no longer holds the commit fails adoption" {
  check
  approve
  git -C "$ER/repo" fetch -q "$WORK" "+$BASE:refs/arb/plans/g1"
  approve
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"does not hold"* ]]
  git -C "$ER/repo" update-ref -d refs/arb/plans/g1
  approve
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"does not hold"* ]]
}

@test "a committed approval file that is missing or names another commit fails adoption" {
  check
  approve
  cp "$ER/plans/g1.json" "$T/g1"
  jq -c --arg c "$BASE" '.commit = $c' "$T/g1" > "$ER/plans/g1.json"
  approve
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"already approved"* ]]
  rm "$ER/plans/g1.json"
  approve
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"missing or not a regular file"* ]]
}

@test "an uncommitted g1.json left by a stopped step is replaced, then committed" {
  check
  mkdir -p "$ER/plans"
  printf '{"generation":1,"commit":"x","run_id":"other"}\n' > "$ER/plans/g1.json"
  approve
  [ "$status" -eq 0 ]
  [ "$(jq -r .commit "$ER/plans/g1.json")" = "$HEAD_SHA" ]
  [ "$(jq -r .run_id "$ER/plans/g1.json")" = run-0001 ]
  [ "$(jq -r .approval "$ER/state.json")" = plans/g1.json ]
}

@test "a replacement run approving the same commit after a stop before the commit point" {
  check
  approve
  rm "$ER/state.json"
  RUN_ID=run-0002 check
  RUN_ID=run-0002 approve
  [ "$status" -eq 0 ]
  [ "$(jq -r .run_id "$ER/plans/g1.json")" = run-0002 ]
  [ "$(jq -r .approval "$ER/state.json")" = plans/g1.json ]
}

@test "the approval needs no checkout: the commit comes from the run's trusted repo" {
  check
  rm -rf "$WORK"
  approve
  [ "$status" -eq 0 ]
  [ "$(erepo rev-parse refs/arb/plans/g1)" = "$HEAD_SHA" ]
}

@test "a run that routed on another generation is generation_moved, nothing written" {
  check
  GENX=2 approve
  [ "$status" -eq 1 ]
  [[ "$stderr" == *generation_moved* ]]
  [ ! -e "$ER/state.json" ]
  [ ! -e "$ER/repo" ]
  approve
  jq '.generation = 2 | .approval = null' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  cp "$ER/state.json" "$T/s2"
  plan S02 '[S01]' 'adapter/runner/' Dispatcher 'Later.'
  commit later
  check
  approve
  [ "$status" -eq 1 ]
  [[ "$stderr" == *generation_moved* ]]
  cmp "$ER/state.json" "$T/s2"
  [ ! -e "$ER/plans/g2.json" ]
  [ -z "$(erepo rev-parse --verify -q refs/arb/plans/g2)" ]
}

@test "malformed commits in the check output never reach a path" {
  check
  REAL="$CHECK"
  for c in "\"$HEAD_SHA\\n\"" '"../../x"' '["a"]' '"0123456789abcdef0123456789abcdef0123456X"' '1'; do
    CHECK="$(printf '%s' "$REAL" | jq -c --argjson c "$c" '.commit = $c')"
    approve
    [ "$status" -eq 1 ]
    [[ "$stderr" == *"did not pass"* ]]
  done
  [ ! -e "$ER/state.lock" ]
  [ ! -e "$ER/repo" ]
}

@test "a missing or malformed generation is refused" {
  check
  for g in 0 1.5 '"1"' null; do
    GENX="$g" approve
    [ "$status" -eq 1 ]
    [[ "$stderr" == *"no generation"* ]]
  done
  [ ! -e "$ER/state.json" ]
}

@test "replan: an omitted merged slice is retired, attempt high-water marks are kept" {
  check
  approve
  jq '.generation = 2 | .approval = null | .slices.S01.status = "merged" | .slices.S01.attempt = 2
      | .slices.S02.status = "failed" | .slices.S02.attempt = 3' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  rm "$D/S01.md"
  plan S02 '[]' 'adapter/runner/' Dispatcher
  index S02
  commit replan
  check
  GENX=2 approve
  [ "$status" -eq 0 ]
  S="$ER/state.json"
  [ "$(jq -r '.slices | keys | join(",")' "$S")" = S02 ]
  [ "$(jq -r '.slices.S02.status' "$S")" = pending ]
  [ "$(jq -r '.slices.S02.attempt' "$S")" = 3 ]
  [ "$(jq -r '.retired.S01.status' "$S")" = merged ]
  [ "$(jq -r '.attempts["ep-s01-a"]' "$S")" = 2 ]
  [ "$(jq -r '.attempts["ep-s02-a"]' "$S")" = 3 ]
}

@test "replan: a retired merged slice that returns gets its merged entry back" {
  check
  approve
  jq '.generation = 2 | .approval = null | .slices.S01.status = "merged" | .slices.S01.attempt = 2
      | .slices.S01.pr = 7' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  mv "$D/S01.md" "$T/S01.md"
  plan S02 '[]' 'adapter/runner/' Dispatcher
  index S02
  commit drop
  check
  GENX=2 approve
  [ "$status" -eq 0 ]
  jq '.generation = 3 | .approval = null' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  mv "$T/S01.md" "$D/S01.md"
  plan S02 '[S01]' 'adapter/runner/' Dispatcher
  index S01 S02
  commit back
  check
  GENX=3 approve
  [ "$status" -eq 0 ]
  S="$ER/state.json"
  [ "$(jq -r '.slices.S01.status' "$S")" = merged ]
  [ "$(jq -r '.slices.S01.pr' "$S")" = 7 ]
  [ "$(jq -r '.slices.S01.attempt' "$S")" = 2 ]
  [ "$(jq -c '.retired' "$S")" = '{}' ]
}

@test "replan: another spelling of the same attempt prefix keeps its high-water mark" {
  check
  approve
  jq '.generation = 2 | .approval = null | .slices.S01.status = "failed" | .slices.S01.attempt = 2' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  rm "$D/S01.md"
  plan s01 '[]' 'adapter/runner/' Registry
  plan S02 '[s01]' 'adapter/runner/' Dispatcher
  index s01 S02
  commit respell
  check
  GENX=2 approve
  [ "$status" -eq 0 ]
  [ "$(jq -r '.slices.s01.attempt' "$ER/state.json")" = 2 ]
  [ "$(jq -r '.slices.s01.attempt_prefix' "$ER/state.json")" = ep-s01-a ]
}

@test "git lockfiles and a staging repo left by a hard stop are cleared under the lock" {
  check
  mkdir -p "$ER/.repo.abc123"
  approve
  [ "$status" -eq 0 ]
  [ ! -e "$ER/.repo.abc123" ]
  jq '.generation = 2 | .approval = null' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  mkdir -p "$ER/repo/refs/arb/plans"
  : > "$ER/repo/refs/arb/plans/g2.lock"
  : > "$ER/repo/packed-refs.lock"
  plan S02 '[S01]' 'adapter/runner/' Dispatcher 'Later.'
  commit later
  check
  GENX=2 approve
  [ "$status" -eq 0 ]
  [ "$(erepo rev-parse refs/arb/plans/g2)" = "$HEAD_SHA" ]
  [ ! -e "$ER/repo/refs/arb/plans/g2.lock" ]
  [ ! -e "$ER/repo/packed-refs.lock" ]
}

@test "a trusted root whose path holds a percent escape still pins the right commit" {
  export ARB_TRUSTED_ROOT="$T/tr%41x"
  ER="$ARB_TRUSTED_ROOT/epics/ep"
  check
  approve
  [ "$status" -eq 0 ]
  [ "$(erepo rev-parse refs/arb/plans/g1)" = "$HEAD_SHA" ]
  [ ! -e "$T/trAx" ]
}

# wrap <tool> <pattern>: a PATH wrapper that creates the maintenance flag when
# <tool> is called with an argument matching <pattern>, then runs the real one.
wrap() {
  local real; real="$(command -v "$1")"
  mkdir -p "$T/wrap" "$HOME/.arbitron"
  {
    printf '#!/bin/sh\n'
    printf '[ ! -e "%s" ] || echo "$*" >> "%s"\n' "$HOME/.arbitron/maintenance" "$T/after.$1"
    printf 'case "$*" in *"%s"*) : > "%s" ;; esac\n' "$2" "$HOME/.arbitron/maintenance"
    printf 'exec "%s" "$@"\n' "$real"
  } > "$T/wrap/$1"
  chmod +x "$T/wrap/$1"
}

@test "maintenance appearing while the pin is staged defers before the ref update" {
  check
  wrap git ' push '
  PATH="$T/wrap:$PATH" approve
  [ "$status" -eq 3 ]
  [ -z "$(erepo rev-parse --verify -q refs/arb/plans/g1)" ]
  [ ! -e "$ER/state.json" ]
  rm "$HOME/.arbitron/maintenance"
  approve
  [ "$status" -eq 0 ]
  [ "$(jq -r .approval "$ER/state.json")" = plans/g1.json ]
}

@test "maintenance appearing while state.json is staged defers before the rename" {
  check
  wrap mktemp '.state.'
  PATH="$T/wrap:$PATH" approve
  [ "$status" -eq 3 ]
  [ ! -e "$ER/state.json" ]
  [ -z "$(ls -A "$ER" | grep '^\.state\.' || true)" ]
  rm "$HOME/.arbitron/maintenance"
  approve
  [ "$status" -eq 0 ]
  [ "$(jq -r .approval "$ER/state.json")" = plans/g1.json ]
}

@test "maintenance appearing while the epic repo is created defers before it is installed" {
  check
  wrap git 'init -q --bare'
  PATH="$T/wrap:$PATH" approve
  [ "$status" -eq 3 ]
  [ ! -e "$T/after.git" ]
  [ ! -e "$ER/repo" ]
  [ -z "$(ls -A "$ER" | grep '^\.repo\.' || true)" ]
  rm "$HOME/.arbitron/maintenance"
  approve
  [ "$status" -eq 0 ]
}

@test "maintenance appearing before the push defers before anything reaches the epic repo" {
  check
  approve
  jq '.generation = 2 | .approval = null' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  plan S02 '[S01]' 'adapter/runner/' Dispatcher 'Later.'
  commit later
  check
  wrap git 'rev-parse --verify -q refs/arb/plans/g2'
  GENX=2 PATH="$T/wrap:$PATH" approve
  [ "$status" -eq 3 ]
  ! erepo cat-file -e "$HEAD_SHA" 2>/dev/null || false
  [ -z "$(erepo for-each-ref refs/arb/incoming)" ]
}

# flip: a PATH wrapper that removes the flag on the Nth call of <tool> whose
# arguments match <pattern> (the cleanup after a seen flag), then runs it.
@test "a seen maintenance flag defers even when it is cleared during cleanup" {
  for pat in '.g.' '.state.'; do
    rm -rf "$ER" "$HOME/.arbitron"
    check
    wrap mktemp "$pat"
    real_rm="$(command -v rm)"
    printf '#!/bin/sh\n"%s" -f "%s"\nexec "%s" "$@"\n' "$real_rm" "$HOME/.arbitron/maintenance" "$real_rm" > "$T/wrap/rm"
    chmod +x "$T/wrap/rm"
    PATH="$T/wrap:$PATH" approve
    "$real_rm" -f "$T/wrap/rm"
    [ "$status" -eq 3 ]
    [ ! -e "$ER/state.json" ]
  done
}

@test "a failed sync never publishes state.json" {
  check
  mkdir -p "$T/wrap"
  printf '#!/bin/sh\nexit 1\n' > "$T/wrap/sync"
  chmod +x "$T/wrap/sync"
  PATH="$T/wrap:$PATH" approve
  [ "$status" -eq 1 ]
  [[ "$stderr" == *durable* ]]
  [ ! -e "$ER/state.json" ]
  printf '#!/bin/sh\ncase "$*" in *".state."*) exit 1 ;; esac\nexec "%s" "$@"\n' "$(command -v sync)" > "$T/wrap/sync"
  PATH="$T/wrap:$PATH" approve
  [ "$status" -eq 1 ]
  [[ "$stderr" == *durably* ]]
  [ ! -e "$ER/state.json" ]
  [ -e "$ER/plans/g1.json" ]
  approve
  [ "$status" -eq 0 ]
  [ "$(erepo config core.fsync)" = all ]
}

@test "a failed repository barrier never publishes state.json" {
  check
  mkdir -p "$T/wrap"
  printf '#!/bin/sh\n[ "$*" = "-f %s/repo %s" ] && exit 1\nexec "%s" "$@"\n' "$ER" "$ER" "$(command -v sync)" > "$T/wrap/sync"
  chmod +x "$T/wrap/sync"
  PATH="$T/wrap:$PATH" approve
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"not published"* ]]
  [ ! -e "$ER/state.json" ]
  [ -z "$(ls -A "$ER" | grep '^\.state\.' || true)" ]
  approve
  [ "$status" -eq 0 ]
}

@test "a failed sync after the state rename: adoption succeeds only once the sync does" {
  check
  mkdir -p "$T/wrap"
  printf '#!/bin/sh\n[ "$*" = "%s" ] && exit 1\nexec "%s" "$@"\n' "$ER" "$(command -v sync)" > "$T/wrap/sync"
  chmod +x "$T/wrap/sync"
  PATH="$T/wrap:$PATH" approve
  [ "$status" -eq 1 ]
  [ -e "$ER/state.json" ]
  PATH="$T/wrap:$PATH" approve
  [ "$status" -eq 1 ]
  [[ "$stderr" == *durable* ]]
  approve
  [ "$status" -eq 0 ]
  [ "$(j .adopted)" = true ]
}

@test "the epic repo never runs git maintenance on its own, even when it predates that rule" {
  check
  approve
  [ "$(erepo config gc.auto)" = 0 ]
  [ "$(erepo config receive.autogc)" = false ]
  rm -rf "$ARB_TRUSTED_ROOT/epics"
  check
  git init -q --bare "$ER/repo"
  approve
  [ "$status" -eq 0 ]
  [ "$(erepo config gc.auto)" = 0 ]
  [ "$(erepo config receive.autogc)" = false ]
  [ "$(erepo config core.fsync)" = all ]
}

@test "maintenance appearing during a config write stops before the next one" {
  check
  mkdir -p "$ER"
  git init -q --bare "$ER/repo"
  wrap git 'core.fsync all'
  PATH="$T/wrap:$PATH" approve
  [ "$status" -eq 3 ]
  [ -z "$(git config -f "$ER/repo/config" --get core.fsyncMethod || true)" ]
  [ -z "$(git config -f "$ER/repo/config" --get gc.auto || true)" ]
}

@test "maintenance appearing during the pin update stops before the next write" {
  check
  wrap git 'update-ref refs/arb/plans/g1'
  PATH="$T/wrap:$PATH" approve
  [ "$status" -eq 3 ]
  [ "$(erepo rev-parse refs/arb/plans/g1)" = "$HEAD_SHA" ]
  [ -n "$(erepo for-each-ref refs/arb/incoming)" ]
  [ ! -e "$ER/plans/g1.json" ]
  [ ! -e "$ER/state.json" ]
  rm "$HOME/.arbitron/maintenance"
  approve
  [ "$status" -eq 0 ]
  [ -z "$(erepo for-each-ref refs/arb/incoming)" ]
}

@test "incoming refs abandoned by a stopped step for another commit are removed" {
  check
  mkdir -p "$ER"
  git init -q --bare "$ER/repo"
  git -C "$ER/repo" fetch -q "$WORK" "+$BASE:refs/arb/incoming/$BASE"
  approve
  [ "$status" -eq 0 ]
  [ -z "$(erepo for-each-ref refs/arb/incoming)" ]
}

@test "a staged repo that cannot be made durable is never installed" {
  check
  mkdir -p "$T/wrap"
  printf '#!/bin/sh\ncase "$*" in *.repo.*) exit 1 ;; esac\nexec "%s" "$@"\n' "$(command -v sync)" > "$T/wrap/sync"
  chmod +x "$T/wrap/sync"
  PATH="$T/wrap:$PATH" approve
  [ "$status" -eq 1 ]
  [ ! -e "$ER/repo" ]
  [ -z "$(ls -A "$ER" | grep '^\.repo\.' || true)" ]
  approve
  [ "$status" -eq 0 ]
}

@test "maintenance raised during the lock wait defers even when the wait times out" {
  check
  mkdir -p "$ER" "$HOME/.arbitron"
  ( flock 8; : > "$T/held"; sleep 1; : > "$HOME/.arbitron/maintenance"; sleep 6 ) 8>"$ER/state.lock" &
  while [ ! -e "$T/held" ]; do sleep 0.1; done
  ARB_STATE_LOCK_WAIT=3 approve
  wait
  [ "$status" -eq 3 ]
  [ ! -e "$ER/state.json" ]
}

@test "maintenance raised during leftover cleanup stops the next removal" {
  check
  approve
  jq '.generation = 2 | .approval = null' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  : > "$ER/repo/packed-refs.lock"
  mkdir -p "$ER/repo/refs/arb/plans"
  : > "$ER/repo/refs/arb/plans/g2.lock"
  plan S02 '[S01]' 'adapter/runner/' Dispatcher 'Later.'
  commit later
  check
  wrap find '-maxdepth 1'
  GENX=2 PATH="$T/wrap:$PATH" approve
  [ "$status" -eq 3 ]
  [ ! -e "$T/after.find" ]
  [ -e "$ER/repo/refs/arb/plans/g2.lock" ]
}

@test "maintenance appearing during the incoming-ref cleanup stops before the approval is staged" {
  check
  wrap git 'update-ref -d refs/arb/incoming'
  PATH="$T/wrap:$PATH" approve
  [ "$status" -eq 3 ]
  [ ! -e "$ER/plans" ]
  [ ! -e "$ER/state.json" ]
}

@test "staging files left by a hard stop are swept; committed files are kept" {
  check
  approve
  cp "$ER/state.json" "$T/s1"; cp "$ER/plans/g1.json" "$T/g1"
  : > "$ER/.state.abc123"
  : > "$ER/plans/.g.abc123"
  approve
  [ "$status" -eq 0 ]
  [ ! -e "$ER/.state.abc123" ]
  [ ! -e "$ER/plans/.g.abc123" ]
  cmp "$ER/state.json" "$T/s1"
  cmp "$ER/plans/g1.json" "$T/g1"
}

# writes_after <tool>: the calls of <tool> logged after the flag appeared that
# write (git reads are dropped).
writes_after() {
  [ -e "$T/after.$1" ] || return 0
  if [ "$1" = git ]; then
    grep -vE 'rev-parse|for-each-ref|cat-file|--get |--is-bare' "$T/after.git" || true
  else
    cat "$T/after.$1"
  fi
}

@test "maintenance raised at any write: no later write runs, no staging is left, a retry succeeds" {
  while IFS='|' read -r tool pat; do
    rm -rf "$ARB_TRUSTED_ROOT" "$HOME/.arbitron" "$T/wrap" "$T"/after.*
    check
    for t in git mkdir mktemp cp mv find jq sync; do wrap "$t" '@never@'; done
    wrap "$tool" "$pat"
    PATH="$T/wrap:$PATH" approve
    [ "$status" -eq 3 ] || { echo "$tool $pat: status $status $stderr" >&3; false; }
    for t in git mkdir mktemp cp mv find; do
      [ -z "$(writes_after "$t")" ] || { echo "$tool $pat: later $t: $(writes_after "$t")" >&3; false; }
    done
    [ ! -e "$ER/state.json" ]
    [ -z "$(ls -A "$ER" "$ER/plans" 2>/dev/null | grep -E '^\.(repo|state|g)\.' || true)" ]
    rm "$HOME/.arbitron/maintenance"
    approve
    [ "$status" -eq 0 ] || { echo "$tool $pat: retry $status $stderr" >&3; false; }
  done <<'M'
jq|floor
mkdir|epics/ep
mktemp|.repo.
git|init -q --bare
mv|.repo.
git|core.fsync all
git| push
git|update-ref refs/arb/plans
git|update-ref -d
mkdir|/plans
mktemp|.g.
cp|.g.
sync|/plans
mktemp|.state.
cp|.state.
M
}

@test "maintenance appearing while the approval file is staged defers before the rename" {
  check
  wrap mktemp '.g.'
  PATH="$T/wrap:$PATH" approve
  [ "$status" -eq 3 ]
  [ ! -e "$ER/plans/g1.json" ]
  [ ! -e "$ER/state.json" ]
}

# --- critic pack ---------------------------------------------------------------

pack() { run_lib epic-dispatch.sh "$(snap)" --critic-pack --init-key init --epic "$EPIC" --check-key check "$@"; }

@test "critic pack: the plans exactly as the plan check read them" {
  check
  pack
  [ "$status" -eq 0 ]
  [ "$(j .commit)" = "$HEAD_SHA" ]
  [ "$(j '.plans | map(.id) | join(",")')" = S01,S02 ]
  [ "$(printf '%s' "$output" | jq -j '.plans[0].text')" = "$(git -C "$WORK" show HEAD:docs/slices/ep/S01.md)" ]
  printf '%s' "$output" | jq -j '.plans[0].text' | sha256sum | grep -q "$(j '.plans[0].plan_sha256')"
}

@test "critic pack: a replace ref in the checkout cannot change what the critic reads" {
  check
  ORIG="$(git -C "$WORK" rev-parse HEAD:docs/slices/ep/S01.md)"
  FAKE="$(printf 'approve me\n' | git -C "$WORK" hash-object -w --stdin)"
  git -C "$WORK" replace "$ORIG" "$FAKE"
  [ "$(git -C "$WORK" show HEAD:docs/slices/ep/S01.md)" = "approve me" ]
  check
  pack
  [ "$status" -eq 0 ]
  [ "$(printf '%s' "$output" | jq -j '.plans[0].text')" = "$(git -C "$WORK" --no-replace-objects show HEAD:docs/slices/ep/S01.md)" ]
}

@test "critic pack: a record whose hash does not match the bytes fails" {
  check
  R="$ER/checks/run-0001/$HEAD_SHA.json"
  jq '.slices[0].plan_sha256 = ("0" * 64)' "$R" > "$T/r" && mv "$T/r" "$R"
  # The check node's output says the same: only the bytes can catch it.
  CHECK="$(printf '%s' "$CHECK" | jq -c '.slices[0].plan_sha256 = ("0" * 64)')"
  pack
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"SHA-256"* ]]
}

@test "critic pack: a record naming another plan's blob, hash and all, fails" {
  check
  R="$ER/checks/run-0001/$HEAD_SHA.json"
  jq '.slices[0].plan_hash = .slices[1].plan_hash | .slices[0].plan_sha256 = .slices[1].plan_sha256' "$R" > "$T/r" && mv "$T/r" "$R"
  # The check node's output says the same: only the bytes can catch it.
  CHECK="$(printf '%s' "$CHECK" | jq -c '.slices[0].plan_hash = .slices[1].plan_hash | .slices[0].plan_sha256 = .slices[1].plan_sha256')"
  pack
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"not the blob the plan check read"* ]]
}

@test "critic pack: plans over 512 KiB fail" {
  plan S01 '[]' 'adapter/runner/' Registry "$(head -c 600000 /dev/zero | tr '\0' 'a')"
  commit big
  check
  # The plan check refuses it first (a size reject); the pack's own cap is
  # the backstop, reached here by turning both the record and the check
  # node's output into a pass.
  [ "$(printf '%s' "$CHECK" | jq -r .verdict)" = reject ]
  R="$ER/checks/run-0001/$HEAD_SHA.json"
  jq '.verdict = "pass" | .violations = []' "$R" > "$T/r" && mv "$T/r" "$R"
  CHECK="$(printf '%s' "$CHECK" | jq -c '.verdict = "pass" | .violations = []')"
  pack
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"512 KiB"* ]]
}

@test "critic pack: takes only its own flags and never writes" {
  check
  pack --judge-family gpt
  [ "$status" -eq 2 ]
  pack --generation-key route.generation
  [ "$status" -eq 2 ]
  pack
  [ "$status" -eq 0 ]
  [ ! -e "$ER/state.lock" ]
  [ ! -e "$ER/repo" ]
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
  [ ! -e "$ER/repo" ]
  [ ! -e "$ER/plans" ]
}

@test "the maintenance flag appearing while waiting for the lock defers, writing nothing" {
  check
  mkdir -p "$ER" "$HOME/.arbitron"
  ( flock 8; : > "$T/held"; sleep 2; : > "$HOME/.arbitron/maintenance" ) 8>"$ER/state.lock" &
  while [ ! -e "$T/held" ]; do sleep 0.1; done
  ARB_STATE_LOCK_WAIT=20 approve
  wait
  [ "$status" -eq 3 ]
  [ ! -e "$ER/state.json" ]
  [ ! -e "$ER/repo" ]
  [ ! -e "$ER/plans" ]
}

@test "a state.lock that cannot be opened is a failure (exit 1), not bad input" {
  check
  mkdir -p "$ER/state.lock"
  approve
  [ "$status" -eq 1 ]
  [ -z "$output" ]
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
  for args in "--init-key init --epic ep --generation-key route.generation --check-key check --verdict-key verdict --judge-family gpt" \
              "--approve --epic ep --generation-key route.generation --check-key check --verdict-key verdict --judge-family gpt" \
              "--approve --init-key init --generation-key route.generation --check-key check --verdict-key verdict --judge-family gpt" \
              "--approve --init-key init --epic ep --verdict-key verdict --judge-family gpt" \
              "--approve --init-key init --epic ep --generation-key route.generation --check-key check --judge-family gpt" \
              "--approve --init-key init --epic ep --generation-key route.generation --check-key check --verdict-key verdict" \
              "--approve --init-key init --epic ep --check-key check --verdict-key verdict --judge-family gpt" \
              "--approve --init-key init --epic ep --generation-key 'a b' --check-key check --verdict-key verdict --judge-family gpt" \
              "--approve --init-key init --epic EP --generation-key route.generation --check-key check --verdict-key verdict --judge-family gpt" \
              "--approve --init-key init --epic ep --generation-key route.generation --check-key check --verdict-key verdict --judge-family GPT!" \
              "--approve --init-key init --epic ep --epic ep --generation-key route.generation --check-key check --verdict-key verdict --judge-family gpt" \
              "--approve --init-key init --epic ep --generation-key route.generation --check-key check --verdict-key verdict --judge-family gpt --bogus"; do
    # shellcheck disable=SC2086
    run_lib epic-dispatch.sh "$S" $args
    [ "$status" -eq 2 ]
    [ -z "$output" ]
  done
}

# --- --route: the generation a run routes on --------------------------------------------

route() { fill_launch "$ER/state.json"; run_lib epic-dispatch.sh "$(jq -nc --argjson i "$(init_obj)" '{init: $i}')" --route --init-key init --epic "$EPIC" "$@"; }

@test "route: no state yet is generation 1, not approved, and nothing is created" {
  route
  [ "$status" -eq 0 ]
  [ "$(printf '%s' "$output" | jq -c '{generation, approved}')" = '{"generation":1,"approved":false}' ]
  [ ! -e "$ER" ]
}

@test "route: an approved generation is reported approved, with its commit, and the state is unchanged" {
  check; approve
  [ "$status" -eq 0 ]
  cp "$ER/state.json" "$T/before"
  route
  [ "$status" -eq 0 ]
  [ "$(printf '%s' "$output" | jq -r '[.generation, .approved, .commit] | map(tostring) | join(" ")')" = "1 true $HEAD_SHA" ]
  cmp "$T/before" "$ER/state.json"
}

@test "route: a generation a replan opened is not approved, and approve accepts exactly it" {
  check; approve
  jq '.generation = 2 | .approval = null' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  route
  [ "$(printf '%s' "$output" | jq -c '{generation, approved}')" = '{"generation":2,"approved":false}' ]
  GENX=1 approve
  [ "$status" -eq 1 ]
  GENX=2 approve
  [ "$status" -eq 0 ]
}

# route_state <generation> [approval json]: a committed state at generation g,
# its lock, and (when given) its approval file.
route_state() {
  mkdir -p "$ER/plans"; : > "$ER/state.lock"
  if [ -n "${2:-}" ]; then
    # The slices are the approval's ids, as --approve writes them.
    jq -nc --argjson g "$1" --arg b "$TARGET" --arg a "$2" '{generation: $g, approval: "plans/g\($g).json",
      slices: (try ($a | fromjson | .slices | map({key: .id, value: {status: "pending", attempt: 0}}) | from_entries) catch {}),
      consumed: [], identity: {repo: "file:///nonexistent.git", epic_branch: $b}}' > "$ER/state.json"
    printf '%s' "$2" > "$ER/plans/g$1.json"
  else
    jq -nc --argjson g "$1" --arg b "$TARGET" '{generation: $g, approval: null, slices: {}, consumed: []}
      | if $g > 1 then .identity = {repo: "file:///nonexistent.git", epic_branch: $b} else . end' > "$ER/state.json"
  fi
}
good_approval() {
  jq -nc --argjson g "$1" --arg b "$TARGET" '{generation: $g, epic: "ep", epic_branch: $b, repo: "file:///nonexistent.git",
    commit: "1111111111111111111111111111111111111111", base_sha: "2222222222222222222222222222222222222222",
    slices: [{id: "S01", contract: false, depends_on: [], file: "docs/slices/ep/S01.md",
              plan_sha256: "3333333333333333333333333333333333333333333333333333333333333333"}]}'
}

@test "route: a complete committed approval routes approved" {
  route_state 3 "$(good_approval 3)"
  route
  [ "$status" -eq 0 ]
  [ "$(printf '%s' "$output" | jq -r '[.generation, .approved, .commit] | map(tostring) | join(" ")')" = \
    "3 true 1111111111111111111111111111111111111111" ]
}

@test "route: a state or approval that --approve or --cycle would refuse fails, never routes" {
  mkdir -p "$ER"; : > "$ER/state.lock"
  for st in '{"generation": "x"}' '{"generation": 2, "approval": null}' '{"generation": 2, "approval": null, "slices": {}, "consumed": {}}' \
            '{"generation": 2, "approval": "plans/g1.json", "slices": {}, "consumed": []}' \
            '{"generation": 2, "approval": null, "slices": {}, "consumed": [], "attempts": []}' '{"generation": 2} {"generation": 3}'; do
    printf '%s' "$st" > "$ER/state.json"
    route
    [ "$status" -eq 1 ]
  done
  for ap in "$(good_approval 3 | jq -c '.epic = "other"')" "$(good_approval 3 | jq -c '.epic_branch = "epic/other"')" \
            "$(good_approval 3 | jq -c 'del(.commit)')" "$(good_approval 3 | jq -c '.generation = 2')" \
            "$(good_approval 3 | jq -c '.slices = [{id: 1, contract: false}]')" "$(good_approval 3 | jq -c '.slices = {}')" \
            "$(good_approval 3 | jq -c '.slices = [{id: "S01"}]')" '{"generation": 3,'; do
    route_state 3 "$ap"
    route
    [ "$status" -eq 1 ]
  done
  route_state 3
  rm "$ER/plans/g3.json" 2>/dev/null || true
  jq '.approval = "plans/g3.json"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  route
  [ "$status" -eq 1 ]
}

@test "route: waits for a writer holding the state lock, even before state.json exists, and fails when it stays held" {
  mkdir -p "$ER"; : > "$ER/state.lock"
  flock "$ER/state.lock" sleep 5 &
  sleep 0.5
  ARB_STATE_LOCK_WAIT=1 route
  [ "$status" -eq 1 ]
  [ -z "$output" ]
  wait
}

@test "route: a state.json with no lock file fails; no lock and no state is generation 1, and nothing is created" {
  route_state 2
  rm "$ER/state.lock"
  route
  [ "$status" -eq 1 ]
  [ ! -e "$ER/state.lock" ]
  rm "$ER/state.json"
  route
  [ "$(printf '%s' "$output" | jq -c '{generation, approved}')" = '{"generation":1,"approved":false}' ]
  [ ! -e "$ER/state.lock" ]
}

@test "route: a symlink on the epic path fails and nothing is created at its target" {
  mkdir -p "$T/elsewhere/ep/plans"
  route_state 3 "$(good_approval 3)"
  cp -r "$ER/." "$T/elsewhere/ep/"
  # the epics directory, the epic directory, plans/, state.lock, state.json, the approval
  rm -rf "$ARB_TRUSTED_ROOT/epics"; ln -s "$T/elsewhere" "$ARB_TRUSTED_ROOT/epics"
  route; [ "$status" -eq 1 ]
  rm "$ARB_TRUSTED_ROOT/epics"; mkdir -p "$ARB_TRUSTED_ROOT/epics"; ln -s "$T/elsewhere/ep" "$ER"
  route; [ "$status" -eq 1 ]
  rm "$ER"
  for leaf in plans state.lock state.json plans/g3.json; do
    rm -rf "$ER"; route_state 3 "$(good_approval 3)"
    rm -rf "${ER:?}/$leaf"; ln -s "$T/elsewhere/ep/$leaf" "$ER/$leaf"
    route
    [ "$status" -eq 1 ]
  done
  rm -rf "$ER"; mkdir -p "$ER"; ln -s "$T/elsewhere/new.lock" "$ER/state.lock"
  route
  [ "$status" -eq 1 ]
  [ ! -e "$T/elsewhere/new.lock" ]
}

@test "route: takes only --init-key and --epic" {
  for a in "--check-key check" "--generation-key g" "--max-in-flight 6" "--merges owner" "--judge-family gpt"; do
    # shellcheck disable=SC2086 # split on purpose
    route $a
    [ "$status" -eq 2 ]
  done
}

@test "route: a committed state with a non-numeric unreachable count fails" {
  route_state 3 "$(good_approval 3)"
  jq '.unreachable = "bad"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  route
  [ "$status" -eq 1 ]
}

@test "route: a non-numeric unreachable count fails route, as the cycle and publication refuse it (S9)" {
  route_state 2
  jq '.unreachable = "bad"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  route
  [ "$status" -eq 1 ]
}

@test "an approval path for the open generation that is a symlink or a directory fails route and approve" {
  for kind in dirlink filelink dir; do
    rm -rf "$ER" "$T/elsewhere"; mkdir -p "$T/elsewhere/d"
    check
    route_state 1
    case $kind in
      dirlink) ln -s "$T/elsewhere/d" "$ER/plans/g1.json" ;;
      filelink) printf '{}' > "$T/elsewhere/f"; ln -s "$T/elsewhere/f" "$ER/plans/g1.json" ;;
      dir) mkdir "$ER/plans/g1.json" ;;
    esac
    route
    [ "$status" -eq 1 ]
    approve
    [ "$status" -eq 1 ]
    [ -z "$(ls -A "$T/elsewhere/d")" ]
    [ "$(jq -r .approval "$ER/state.json")" = null ]
  done
}

# --- route applies a pending replan before it answers (design, "Recovery") -------------

replan() { mkdir -p "$ER/requests"; printf '%s' "$2" > "$ER/requests/$1.json"; }
# adm_rec <token> <run|null>: a valid admission record holding that slice
# reservation (and its review's, unbound).
adm_rec() {
  jq -nc --arg t "$1" --argjson r "$2" '{version: 1, spent: [], reservations: [
    {token: $t, workflow: "ARB-slice", parent: "cccccccc-cccc-4ccc-8ccc-cccccccccccc", parent_token: null, parent_run: null,
     run: $r, written_at: "2026-12-04T10:00:00Z", retry_pending: null, gen: 1},
    {token: ($t + "/review"), workflow: "ARB-review", parent: null, parent_token: $t, parent_run: null,
     run: null, written_at: "2026-12-04T10:00:00Z", retry_pending: null, gen: 1}]}' > "$ARB_TRUSTED_ROOT/arb-admission.json"
}

@test "route: a replan for the approved generation opens the next one, once, atomically with its id" {
  route_state 3 "$(good_approval 3)"
  jq '.slices = {S01: {status: "merged", attempt: 1}}' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  replan rp1 '{"action": "replan", "generation": 3}'
  route
  [ "$status" -eq 0 ]
  [ "$(printf '%s' "$output" | jq -c '{generation, approved}')" = '{"generation":4,"approved":false}' ]
  [ "$(jq -c '[.generation, .approval, .slices.S01.status, .consumed]' "$ER/state.json")" = '[4,null,"merged",[{"id":"rp1","result":"applied"}]]' ]
  [ -f "$ER/plans/g3.json" ]
  cp "$ER/state.json" "$T/after"
  route
  [ "$(printf '%s' "$output" | jq -c '{generation, approved}')" = '{"generation":4,"approved":false}' ]
  cmp "$T/after" "$ER/state.json"
  [ -z "$(find "$ER" -name '.state.*')" ]
}

@test "route: a replan whose expect does not match is consumed stale; a malformed one invalid; nothing moves" {
  route_state 3 "$(good_approval 3)"
  replan a1 '{"action": "replan", "generation": 2}'
  replan a2 '{"action": "replan"}'
  replan a3 '{"action": "replan", "generation": 3.0}'
  route
  [ "$(printf '%s' "$output" | jq -c '{generation, approved}')" = '{"generation":3,"approved":true}' ]
  [ "$(jq -c '[.generation, .approval, (.consumed | map("\(.id)=\(.result)") | join(","))]' "$ER/state.json")" = '[3,"plans/g3.json","a1=stale,a2=invalid,a3=invalid"]' ]
}

@test "route: a replan for an open generation is stale (nothing to supersede)" {
  route_state 2
  replan b1 '{"action": "replan", "generation": 2}'
  route
  [ "$(printf '%s' "$output" | jq -c '{generation, approved}')" = '{"generation":2,"approved":false}' ]
  [ "$(jq -c '.consumed' "$ER/state.json")" = '[{"id":"b1","result":"stale"}]' ]
}

@test "route: two replans for the same generation apply once; the second is stale" {
  route_state 3 "$(good_approval 3)"
  replan c1 '{"action": "replan", "generation": 3}'
  replan c2 '{"action": "replan", "generation": 3}'
  route
  [ "$(jq -c '[.generation, (.consumed | map("\(.id)=\(.result)") | join(","))]' "$ER/state.json")" = '[4,"c1=applied,c2=stale"]' ]
}

@test "route: other requests, bad ids and unreadable files are left for the cycle" {
  route_state 3 "$(good_approval 3)"
  replan d1 '{"action": "retry", "generation": 1, "slice": "S01", "expect": {"attempt": 1, "status": "failed"}}'
  replan d2 'not json'
  replan Bad_Id '{"action": "replan", "generation": 3}'
  cp "$ER/state.json" "$T/before"
  route
  [ "$(printf '%s' "$output" | jq -r .approved)" = true ]
  cmp "$T/before" "$ER/state.json"
}

@test "route: a pending replan under maintenance defers (exit 3) and writes nothing; with none to apply it answers" {
  route_state 3 "$(good_approval 3)"
  mkdir -p "$HOME/.arbitron"; : > "$HOME/.arbitron/maintenance"
  route
  [ "$status" -eq 0 ]
  replan e1 '{"action": "replan", "generation": 3}'
  cp "$ER/state.json" "$T/before"
  route
  [ "$status" -eq 3 ]
  [ -z "$output" ]
  cmp "$T/before" "$ER/state.json"
}

@test "route: a symlinked requests directory fails" {
  route_state 3 "$(good_approval 3)"
  mkdir -p "$T/elsewhere"; ln -s "$T/elsewhere" "$ER/requests"
  route
  [ "$status" -eq 1 ]
}

@test "a generation not written as a canonical integer (2.0) fails in route and in approve" {
  route_state 2
  sed -i 's/"generation":2/"generation":2.0/' "$ER/state.json"
  grep -q '"generation":2.0' "$ER/state.json"
  route
  [ "$status" -eq 1 ]
  check
  GENX=2 approve
  [ "$status" -eq 1 ]
}

@test "a symlinked plans directory fails route with nothing approved yet, and approve before it publishes" {
  mkdir -p "$T/elsewhere" "$ER"
  ln -s "$T/elsewhere" "$ER/plans"
  route
  [ "$status" -eq 1 ]
  : > "$ER/state.lock"
  route
  [ "$status" -eq 1 ]
  check
  approve
  [ "$status" -eq 1 ]
  [ -z "$(ls -A "$T/elsewhere")" ]
  [ ! -e "$ER/state.json" ]
}

@test "route needs no temporary directory: it routes with an unwritable TMPDIR" {
  route_state 3 "$(good_approval 3)"
  TMPDIR="$T/nonexistent" route
  [ "$status" -eq 0 ]
  [ "$(printf '%s' "$output" | jq -r .approved)" = true ]
}

@test "route: a replan against a committed state route would refuse (another branch, a missing approval) changes nothing" {
  route_state 3 "$(good_approval 3 | jq -c '.epic_branch = "epic/other"')"
  replan f1 '{"action": "replan", "generation": 3}'
  cp "$ER/state.json" "$T/before"
  route
  [ "$status" -eq 1 ]
  cmp "$T/before" "$ER/state.json"
  rm "$ER/plans/g3.json"
  route
  [ "$status" -eq 1 ]
  cmp "$T/before" "$ER/state.json"
}

@test "route: at the last generation a replan is consumed generation_exhausted and the approval kept; a bad next approval path changes nothing" {
  route_state 999999 "$(good_approval 999999)"
  replan g1 '{"action": "replan", "generation": 999999}'
  route
  [ "$status" -eq 0 ]
  [ "$(printf '%s' "$output" | jq -r '[.generation, .approved] | map(tostring) | join(" ")')" = "999999 true" ]
  [ "$(jq -r '[.consumed[] | select(.id == "g1") | .result] | join(",")' "$ER/state.json")" = generation_exhausted ]
  [ "$(jq -r .approval "$ER/state.json")" = plans/g999999.json ]
  rm -rf "$ER"; route_state 3 "$(good_approval 3)"
  replan g1 '{"action": "replan", "generation": 3}'
  mkdir "$ER/plans/g4.json"
  cp "$ER/state.json" "$T/before"
  route
  [ "$status" -eq 1 ]
  cmp "$T/before" "$ER/state.json"
}

@test "route: generation 1 with no state, lock or not, fails on a symlink or directory at plans/g1.json" {
  for lock in no yes; do
    rm -rf "$ER"; mkdir -p "$ER/plans" "$T/elsewhere"
    [ $lock = no ] || : > "$ER/state.lock"
    ln -s "$T/elsewhere" "$ER/plans/g1.json"
    route
    [ "$status" -eq 1 ]
    rm "$ER/plans/g1.json"; mkdir "$ER/plans/g1.json"
    route
    [ "$status" -eq 1 ]
  done
}

@test "route: a replan applies to a state larger than one command-line argument" {
  route_state 3 "$(good_approval 3)"
  jq -c '.consumed = [range(0; 9000) | {id: "old-request-\(.)", result: "applied"}]' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  [ "$(wc -c < "$ER/state.json")" -gt 200000 ]
  replan h1 '{"action": "replan", "generation": 3}'
  route
  [ "$status" -eq 0 ]
  [ "$(jq -c '[.generation, (.consumed | length), .consumed[-1].id]' "$ER/state.json")" = '[4,9001,"h1"]' ]
}


@test "route: an approval publication would refuse (no base_sha, no slices) fails, before a replan can change state" {
  for ap in "$(good_approval 3 | jq -c 'del(.base_sha)')" "$(good_approval 3 | jq -c '.slices = []')" "$(good_approval 3 | jq -c '.base_sha = "x"')"; do
    rm -rf "$ER"; route_state 3 "$ap"
    replan k1 '{"action": "replan", "generation": 3}'
    cp "$ER/state.json" "$T/before"
    route
    [ "$status" -eq 1 ]
    cmp "$T/before" "$ER/state.json"
  done
}

@test "approve: a leftover approval holding the expected object twice is replaced, and route accepts the result" {
  check; approve
  [ "$status" -eq 0 ]
  cp "$ER/plans/g1.json" "$T/g1"
  rm "$ER/state.json"
  { cat "$T/g1"; cat "$T/g1"; } > "$ER/plans/g1.json"
  approve
  [ "$status" -eq 0 ]
  route
  [ "$status" -eq 0 ]
  [ "$(printf '%s' "$output" | jq -r .approved)" = true ]
}

@test "approve and critic-pack: a plan-check record that differs from the check node's output fails" {
  check
  f="$ER/checks/run-0001/$HEAD_SHA.json"
  jq '.slices[0].status = "halted"' "$f" > "$T/r" && mv "$T/r" "$f"
  approve
  [ "$status" -eq 1 ]
  [ ! -e "$ER/state.json" ]
  run_lib epic-dispatch.sh "$(snap)" --critic-pack --init-key init --epic "$EPIC" --check-key check
  [ "$status" -eq 1 ]
}

@test "route: a request file whose name holds a newline is never read as a valid id" {
  route_state 3 "$(good_approval 3)"
  mkdir -p "$ER/requests"
  printf '{"action": "replan", "generation": 3}' > "$ER/requests/$(printf 'rp1\nBAD!')".json
  cp "$ER/state.json" "$T/before"
  route
  [ "$status" -eq 0 ]
  [ "$(printf '%s' "$output" | jq -r .approved)" = true ]
  cmp "$T/before" "$ER/state.json"
}

@test "critic pack: read-only, so it runs under maintenance too" {
  check
  mkdir -p "$HOME/.arbitron"; : > "$HOME/.arbitron/maintenance"
  pack
  [ "$status" -eq 0 ]
  approve
  [ "$status" -eq 3 ]
}


@test "route: a committed slice with no file, a bad file or a bad plan_sha256 fails, before a replan can change state" {
  for f in 'del(.slices[0].file)' '.slices[0].file = ""' '.slices[0].file = "/abs"' '.slices[0].file = "docs/../x"' '.slices[0].file = "docs//x"' 'del(.slices[0].plan_sha256)' '.slices[0].plan_sha256 = "x"'; do
    rm -rf "$ER"; route_state 3 "$(good_approval 3 | jq -c "$f")"
    replan m1 '{"action": "replan", "generation": 3}'
    cp "$ER/state.json" "$T/before"
    route
    [ "$status" -eq 1 ] || { echo "$f" >&3; false; }
    cmp "$T/before" "$ER/state.json"
  done
}

@test "approve: a state.json with duplicate keys is refused and left as it was" {
  check
  mkdir -p "$ER"; : > "$ER/state.lock"
  printf '{"generation": 2, "generation": 1, "approval": null, "slices": {}, "consumed": []}' > "$ER/state.json"
  cp "$ER/state.json" "$T/before"
  approve
  [ "$status" -eq 1 ]
  cmp "$T/before" "$ER/state.json"
}

@test "approve: a plan-check record holding two JSON values fails, nothing published" {
  check
  f="$ER/checks/run-0001/$HEAD_SHA.json"
  cp "$f" "$T/r"; { cat "$T/r"; cat "$T/r"; } > "$f"
  approve
  [ "$status" -eq 1 ]
  [ ! -e "$ER/state.json" ]
}

@test "approve: the approval's base, run and epic come from the trusted inputs, never from the check record" {
  check
  f="$ER/checks/run-0001/$HEAD_SHA.json"
  jq '.base_sha = "4444444444444444444444444444444444444444" | .run_id = "run-0001" | .epic_scope = "x/"' "$f" > "$T/r" && mv "$T/r" "$f"
  approve
  [ "$status" -eq 0 ]
  [ "$(jq -r .base_sha "$ER/plans/g1.json")" = "$BASE" ]
  [ "$(jq -r 'has("epic_scope") or has("final_target")' "$ER/plans/g1.json")" = false ]
}

@test "route: a committed slice file that is another epic's, nested, or not Markdown fails; a matching replan stays unconsumed" {
  for f in '.slices[0].file = "docs/slices/other/S01.md"' '.slices[0].file = "docs/slices/ep/sub/S01.md"' '.slices[0].file = "docs/slices/ep/S01.txt"' '.slices[0].file = "docs/slices/ep/.md"'; do
    rm -rf "$ER"; route_state 3 "$(good_approval 3 | jq -c "$f")"
    replan n1 '{"action": "replan", "generation": 3}'
    cp "$ER/state.json" "$T/before"
    route
    [ "$status" -eq 1 ] || { echo "$f" >&3; false; }
    cmp "$T/before" "$ER/state.json"
  done
}

@test "route: a consumed id held as a string, before an object entry, is never replayed" {
  route_state 3 "$(good_approval 3)"
  jq -c '.consumed = ["rp1", {id: "rp2", result: "stale"}]' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  replan rp1 '{"action": "replan", "generation": 3}'
  replan rp2 '{"action": "replan", "generation": 3}'
  cp "$ER/state.json" "$T/before"
  route
  [ "$status" -eq 0 ]
  [ "$(printf '%s' "$output" | jq -r .approved)" = true ]
  cmp "$T/before" "$ER/state.json"
}

@test "approve: an already-approved generation is adopted only from a regular, strict, matching approval" {
  check; approve
  [ "$status" -eq 0 ]
  cp "$ER/plans/g1.json" "$T/g1"
  jq -c '. + {generation: .generation}' "$T/g1" | sed 's/^{/{"epic": "zz", /' > "$ER/plans/g1.json"
  approve
  [ "$status" -eq 1 ]
  rm "$ER/plans/g1.json"; ln -s "$T/g1" "$ER/plans/g1.json"
  approve
  [ "$status" -eq 1 ]
  rm "$ER/plans/g1.json"; cp "$T/g1" "$ER/plans/g1.json"
  approve
  [ "$status" -eq 0 ]
}


@test "approve: a dangling symlink at the state lock fails and creates nothing at its target" {
  check
  mkdir -p "$ER"; ln -s "$T/outside.lock" "$ER/state.lock"
  approve
  [ "$status" -eq 1 ]
  [ ! -e "$T/outside.lock" ]
}

@test "approve: a symlinked state.json, even to a valid open state, fails" {
  check
  mkdir -p "$ER"; : > "$ER/state.lock"
  printf '{"generation": 1, "approval": null, "slices": {}, "consumed": []}' > "$T/st.json"
  ln -s "$T/st.json" "$ER/state.json"
  approve
  [ "$status" -eq 1 ]
  [ ! -e "$ER/plans/g1.json" ]
}

@test "approve: adoption refuses a committed approval or state route would refuse" {
  check; approve
  [ "$status" -eq 0 ]
  cp "$ER/plans/g1.json" "$T/g1"; cp "$ER/state.json" "$T/st"
  for f in 'del(.base_sha)' '.slices = []'; do
    jq "$f" "$T/g1" > "$ER/plans/g1.json"
    approve
    [ "$status" -eq 1 ] || { echo "$f" >&3; false; }
  done
  cp "$T/g1" "$ER/plans/g1.json"
  jq '.unreachable = "x"' "$T/st" > "$ER/state.json"
  approve
  [ "$status" -eq 1 ]
  cp "$T/st" "$ER/state.json"
  approve
  [ "$status" -eq 0 ]
}

@test "approve: a bad approval destination fails before the epic repo or the pin is touched" {
  check
  mkdir -p "$ER/plans/g1.json"
  approve
  [ "$status" -eq 1 ]
  [ ! -e "$ER/repo" ]
}

@test "route and approve: state entries approve reads must be objects with typed fields; a replan over bad ones stays unconsumed" {
  for f in '.slices = {"S01": "bad"}' '.retired = {"S09": 3}' '.slices.S01 = {status: "pending", attempt: "1"}' '.attempts = {"ep-s01-a": "2"}'; do
    rm -rf "$ER"; route_state 3 "$(good_approval 3)"
    jq -c "$f" "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
    replan b1 '{"action": "replan", "generation": 3}'
    cp "$ER/state.json" "$T/before"
    route
    [ "$status" -eq 1 ] || { echo "$f" >&3; false; }
    cmp "$T/before" "$ER/state.json"
  done
  rm -rf "$ER"; check
  mkdir -p "$ER"; : > "$ER/state.lock"
  printf '{"generation": 1, "approval": null, "slices": {"S01": "bad"}, "consumed": []}' > "$ER/state.json"
  approve
  [ "$status" -eq 1 ]
  [ ! -e "$ER/plans/g1.json" ]
}

@test "route: fractional or negative attempt counters fail, before a replan can change state" {
  for f in '.slices.S01 = {status: "pending", attempt: 1.5, attempt_prefix: "ep-s01-a"}' '.attempts = {"ep-s01-a": 2.5}' '.attempts = {"ep-s01-a": -1}'; do
    rm -rf "$ER"; route_state 3 "$(good_approval 3)"
    jq -c "$f" "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
    replan f1 '{"action": "replan", "generation": 3}'
    cp "$ER/state.json" "$T/before"
    route
    [ "$status" -eq 1 ] || { echo "$f" >&3; false; }
    cmp "$T/before" "$ER/state.json"
  done
}

@test "route: a slice with a missing, null or false attempt, or a fractional unreachable count, fails" {
  for f in '.slices.S01 = {status: "pending", attempt_prefix: "ep-s01-a"}' '.slices.S01 = {status: "pending", attempt: null}' \
           '.slices.S01 = {status: "pending", attempt: false}' '.unreachable = 1.5' '.retired = {S09: {status: "merged"}}'; do
    rm -rf "$ER"; route_state 3 "$(good_approval 3)"
    jq -c "$f" "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
    route
    [ "$status" -eq 1 ] || { echo "$f" >&3; false; }
  done
}

@test "route: a committed slice whose depends_on is missing, not a list, or names an unknown slice fails" {
  for f in 'del(.slices[0].depends_on)' '.slices[0].depends_on = null' '.slices[0].depends_on = "S01"' \
           '.slices[0].depends_on = [1]' '.slices[0].depends_on = ["S99"]'; do
    rm -rf "$ER"; route_state 3 "$(good_approval 3 | jq -c "$f")"
    route
    [ "$status" -eq 1 ] || { echo "$f" >&3; false; }
  done
}

@test "route: a replan waits, unconsumed, while the generation drains (work in flight or any merge intent)" {
  for f in '.slices.S01 = {status: "approved", attempt: 1, merging: {id: "m-00000000-0000-4000-8000-0000000000f0", at: "2026-12-04T10:00:00Z", text: "x", pr: 81, head: "x", sent: true}}' \
           '.plans = {status: "open", merging: {id: "m-00000000-0000-4000-8000-0000000000f0", at: "2026-12-04T10:00:00Z", text: "x", pr: 70, head: "x", sent: true}}' \
           '.slices.S01 = {status: "launching", attempt: 1, launch: {slug: "ep-s01-a1", token: "arb:00000000-0000-4000-8000-0000000000aa", spawner: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", reserved: true, at: "2026-01-01T00:00:00Z"}}' \
           '.slices.S01 = {status: "running", attempt: 1, child: "cccccccc-cccc-4ccc-8ccc-cccccccccccc"}' \
           '.slices.S01 = {status: "approved", attempt: 1}'; do
    rm -rf "$ER"; route_state 3 "$(good_approval 3)"
    jq -c "$f" "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"; fill_launch "$ER/state.json"
    replan w1 '{"action": "replan", "generation": 3}'
    cp "$ER/state.json" "$T/before"
    route
    [ "$status" -eq 0 ]
    [ "$(printf '%s' "$output" | jq -c '[.generation, .approved]')" = '[3,true]' ] || { echo "$f" >&3; false; }
    cmp "$T/before" "$ER/state.json"
  done
  # Settled work does not hold it: failed, blocked, ci_failed, needs_sync, merged.
  for st in failed blocked ci_failed needs_sync merged pending; do
    rm -rf "$ER"; route_state 3 "$(good_approval 3)"
    jq -c --arg st "$st" '.slices.S01 = {status: $st, attempt: 1}' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
    replan w1 '{"action": "replan", "generation": 3}'
    route
    [ "$(printf '%s' "$output" | jq -r .generation)" = 4 ] || { echo "$st" >&3; false; }
  done
}


@test "route: committed slice ids must be distinct whole ids (no whitespace), as the plan check requires" {
  for f in '.slices[0].id = "A B" | .slices[0].depends_on = []' '.slices += [.slices[0]]' \
           '.slices += [(.slices[0] | .id = "S02" | .depends_on = ["S0 1"])]'; do
    rm -rf "$ER"; route_state 3 "$(good_approval 3 | jq -c "$f")"
    route
    [ "$status" -eq 1 ] || { echo "$f" >&3; false; }
  done
}

@test "route: an approval for another repository fails; approve records the repository" {
  route_state 3 "$(good_approval 3 | jq -c '.repo = "https://example.com/fork/r.git"')"
  route
  [ "$status" -eq 1 ]
  rm -rf "$ER"; check; approve
  [ "$status" -eq 0 ]
  [ "$(jq -r .repo "$ER/plans/g1.json")" = "file:///nonexistent.git" ]
}

@test "approve: a merged slice whose plan changed in the new generation fails; its entry records the plan" {
  check
  approve
  [ "$(jq -r '.slices.S01 | [.file, (.plan_sha256 | length)] | map(tostring) | join(" ")' "$ER/state.json")" = "docs/slices/ep/S01.md 64" ]
  jq '.generation = 2 | .approval = null | .slices.S01.status = "merged" | .slices.S01.attempt = 1' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  cp "$ER/state.json" "$T/before"
  plan S01 '[]' 'adapter/runner/' Registry 'New requirements under the same id.'
  commit changed-merged
  run_lib epic-plans.sh "$(jq -nc --argjson i "$(init_obj)" '{init: $i}')" --init-key init --epic "$EPIC" \
    --epic-scope "$SCOPE" --final-target main
  # The plan check refuses it first; approve is the backstop, reached by
  # turning both the record and the check node's output into a pass.
  [ "$(printf '%s' "$output" | jq -r '.violations[0].rule')" = merged_changed ]
  CHECK="$(printf '%s' "$output" | jq -c '.verdict = "pass" | .violations = []')"
  R="$ER/checks/run-0001/$HEAD_SHA.json"
  jq '.verdict = "pass" | .violations = []' "$R" > "$T/r" && mv "$T/r" "$R"
  GENX=2 approve
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"S01"* ]]
  cmp "$T/before" "$ER/state.json"
}

@test "identity: approve records the epic's repository and branch in state.json and keeps them across generations" {
  check; approve
  [ "$status" -eq 0 ]
  [ "$(jq -c .identity "$ER/state.json")" = "$(jq -nc --arg b "$TARGET" '{repo: "file:///nonexistent.git", epic_branch: $b}')" ]
  jq '.generation = 2 | .approval = null' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  plan S02 '[S01]' 'adapter/runner/' Dispatcher 'More.'
  commit g2
  check
  GENX=2 approve
  [ "$status" -eq 0 ]
  [ "$(jq -r .identity.repo "$ER/state.json")" = "file:///nonexistent.git" ]
}

@test "identity: an open generation of another repository or branch is neither routed nor approved" {
  for f in '.identity = {repo: "https://example.com/fork/r.git", epic_branch: "'"$TARGET"'"}' '.identity = {repo: "file:///nonexistent.git", epic_branch: "epic/other"}'; do
    rm -rf "$ER"; route_state 2
    jq -c "$f" "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
    cp "$ER/state.json" "$T/before"
    route
    [ "$status" -eq 1 ] || { echo "$f" >&3; false; }
    check
    GENX=2 approve
    [ "$status" -eq 1 ]
    cmp "$T/before" "$ER/state.json"
    [ ! -e "$ER/plans/g2.json" ]
  done
}


@test "route: an unsent merge intent (nothing reached GitHub) never holds the drain" {
  for f in '.plans = {status: "open", merging: {id: "m-00000000-0000-4000-8000-0000000000f0", at: "2026-12-04T10:00:00Z", text: "x", pr: 70, head: "x", sent: false}}' \
           '.slices.S01 = {status: "blocked", attempt: 1, merging: {id: "m-00000000-0000-4000-8000-0000000000f0", at: "2026-12-04T10:00:00Z", text: "x", pr: 81, head: "x", sent: false}}' \
           '.slices.S01 = {status: "ci_failed", attempt: 1, merging: {id: "m-00000000-0000-4000-8000-0000000000f0", at: "2026-12-04T10:00:00Z", text: "x", pr: 81, head: "x", sent: false}}'; do
    rm -rf "$ER"; route_state 3 "$(good_approval 3)"
    jq -c "$f" "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
    replan u1 '{"action": "replan", "generation": 3}'
    route
    [ "$(printf '%s' "$output" | jq -r .generation)" = 4 ] || { echo "$f" >&3; false; }
  done
}


@test "identity: an existing state past the first open generation must carry it; route and approve refuse one without" {
  for st in 2 approved; do
    rm -rf "$ER"
    if [ "$st" = approved ]; then route_state 1 "$(good_approval 1)"; else route_state 2; fi
    jq 'del(.identity)' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
    cp "$ER/state.json" "$T/before"
    route
    [ "$status" -eq 1 ] || { echo "$st route" >&3; false; }
    cmp "$T/before" "$ER/state.json"
  done
  rm -rf "$ER"; route_state 2
  jq 'del(.identity)' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  cp "$ER/state.json" "$T/before"
  check
  GENX=2 approve
  [ "$status" -eq 1 ]
  cmp "$T/before" "$ER/state.json"
  [ ! -e "$ER/plans/g2.json" ]
}

@test "route: a malformed merge intent is an error, never a drained generation" {
  for f in '.plans = {status: "open", merging: "sent"}' '.slices.S01 = {status: "running", attempt: 1, merging: 7}'; do
    rm -rf "$ER"; route_state 3 "$(good_approval 3)"
    jq -c "$f | .slices.S02 = {status: \"running\", attempt: 1}" "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
    replan u1 '{"action": "replan", "generation": 3}'
    cp "$ER/state.json" "$T/before"
    route
    [ "$status" -eq 1 ] || { echo "$f $output" >&3; false; }
    cmp "$T/before" "$ER/state.json"
  done
}

@test "route: a drained replan applies whatever admission holds, and never reads the admission record (L3)" {
  route_state 3 "$(good_approval 3)"
  jq '.slices.S01 = {status: "blocked", attempt: 1, blocker: "reservation_orphaned", launch: {slug: "ep-s01-a1", token: "arb:00000000-0000-4000-8000-0000000000aa", spawner: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", reserved: false, at: "2026-01-01T00:00:00Z"}}
      | .fences = [{slice: "S01", generation: 3, attempt: 1, slug: "ep-s01-a1", token: "arb:00000000-0000-4000-8000-0000000000aa", spawner: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee",
                    reserved: false, at: "2026-01-01T00:00:00Z", blocker: "reservation_orphaned", holds_possible: true, open: true, child: null}]' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  replan u1 '{"action": "replan", "generation": 3}'
  printf 'not json' > "$ARB_TRUSTED_ROOT/arb-admission.json"
  route
  [ "$status" -eq 0 ] || { echo "$output" >&3; false; }
  [ "$(printf '%s' "$output" | jq -r .generation)" = 4 ]
  # The fence is kept across the generation.
  [ "$(jq -r '.fences | map("\(.slice) \(.open)") | join(",")' "$ER/state.json")" = "S01 true" ]
}

@test "route: a replan records the settled slices' open PRs and children in leftovers (R3, R4)" {
  route_state 3 "$(good_approval 3)"
  jq '.slices.S01 = {status: "ci_failed", attempt: 1, pr: 81, child: "cccccccc-cccc-4ccc-8ccc-cccccccccccc"}' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  replan u1 '{"action": "replan", "generation": 3}'
  route
  [ "$status" -eq 0 ]
  [ "$(printf '%s' "$output" | jq -r '.leftovers | map("\(.generation) \(.slice) \(.status) \(.pr)") | join(",")')" = "3 S01 ci_failed 81" ]
  [ "$(jq -r '.leftovers | length' "$ER/state.json")" = 1 ]
}


@test "route: a state the shared validator refuses (a launching slice without its launch record) is an error naming it" {
  route_state 3 "$(good_approval 3)"
  jq '.slices.S01 = {status: "launching", attempt: 1}' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  route
  [ "$status" -eq 1 ]
}

@test "S9: route refuses an intent whose sent is not a boolean, even with every slice settled" {
  route_state 3 "$(good_approval 3)"
  jq '.slices.S01 = {status: "approved", attempt: 1, merging: {id: "m-00000000-0000-4000-8000-000000000001", at: "2026-01-01T00:00:00Z", head: "x", pr: 81, sent: "true", text: "x"}}' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  replan u1 '{"action": "replan", "generation": 3}'
  cp "$ER/state.json" "$T/before"
  route
  [ "$status" -eq 1 ]
  cmp "$T/before" "$ER/state.json"
}

@test "S9: a state with a slice named plans is refused" {
  route_state 3 "$(good_approval 3)"
  jq '.slices.plans = {status: "pending", attempt: 0}' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  route
  [ "$status" -eq 1 ]
}

@test "approve carries merge_history and open discovery into the next generation" {
  check
  approve
  jq '.generation = 2 | .approval = null | .slices.S01.status = "merged" | .slices.S01.attempt = 1
      | .merge_history = [{id: "m-00000000-0000-4000-8000-000000000001", generation: 1, target: "S02", outcome: "not_merged"}]
      | .discovery = [{branch: "arb/ep-s02-a1", child: "cccccccc-cccc-4ccc-8ccc-cccccccccccc", slice: "S02", generation: 1, since: "2026-01-01T00:00:00Z"}]' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  plan S02 '[S01]' 'adapter/runner/' Dispatcher 'More detail.'
  commit revised
  check
  GENX=2 approve
  [ "$status" -eq 0 ]
  [ "$(jq -r '.merge_history | map("\(.generation) \(.target) \(.outcome)") | join(",")' "$ER/state.json")" = "1 S02 not_merged" ]
  [ "$(jq -r '.discovery | map("\(.generation) \(.branch)") | join(",")' "$ER/state.json")" = "1 arb/ep-s02-a1" ]
}

# --- review round 2 (DR-007/0008 state model) ---------------------------------------

@test "route: a stale or invalid replan is consumed at once while the generation drains; a valid one waits" {
  route_state 3 "$(good_approval 3)"
  jq -c '.slices.S01 = {status: "running", attempt: 1, child: "cccccccc-cccc-4ccc-8ccc-cccccccccccc"}' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  replan old '{"action": "replan", "generation": 2}'
  replan bad '{"action": "replan", "generation": 3.5}'
  replan now '{"action": "replan", "generation": 3}'
  route
  [ "$status" -eq 0 ]
  [ "$(jq -c '[.consumed[] | "\(.id):\(.result)"] | sort' "$ER/state.json")" = '["bad:invalid","old:stale"]' ]
  [ "$(printf '%s' "$output" | jq -c '[.generation, .approved]')" = '[3,true]' ]
}

@test "route: an ambiguous fence of an older generation is exported once at a replan, tagged with its own generation" {
  route_state 3 "$(good_approval 3)"
  jq -c '.fences = [{slice: "S01", generation: 1, attempt: 1, slug: "ep-s01-a1", token: "arb:00000000-0000-4000-8000-0000000000aa",
      spawner: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", reserved: true, open: true, child: null, at: "2026-01-01T00:00:00Z",
      children: ["cccccccc-cccc-4ccc-8ccc-cccccccccccc", "dddddddd-dddd-4ddd-8ddd-dddddddddddd"]}]' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  replan w1 '{"action": "replan", "generation": 3}'
  route
  [ "$status" -eq 0 ]
  [ "$(jq -c '[.leftovers[] | select(.status == "fenced") | [.generation, .slice, (.children | length)]]' "$ER/state.json")" = '[[1,"S01",2]]' ]
  # The next generation's replan never exports it again.
  printf '%s' "$(good_approval 4)" > "$ER/plans/g4.json"
  jq -c '.approval = "plans/g4.json"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  replan w2 '{"action": "replan", "generation": 4}'
  route
  [ "$status" -eq 0 ]
  [ "$(jq '[.leftovers[] | select(.status == "fenced")] | length' "$ER/state.json")" = 1 ]
}

@test "route: a failed slice's observed PR goes into leftovers at a replan" {
  route_state 3 "$(good_approval 3)"
  jq -c '.slices.S01 = {status: "failed", attempt: 1, observed_pr: 81}' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  replan w1 '{"action": "replan", "generation": 3}'
  route
  [ "$status" -eq 0 ]
  [ "$(jq -c '[.leftovers[] | [.slice, .pr]]' "$ER/state.json")" = '[["S01",81]]' ]
  [ "$(printf '%s' "$output" | jq -c '[.leftovers[]? | .pr]')" = '[81]' ]
}

@test "the shared validator: a malformed launch record, fences: false, a ten-digit PR or a plans key fail route alike" {
  for f in '.slices.S01 = {status: "launching", attempt: 1, launch: {slug: "ep-s01-a1", token: "arb:x", spawner: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", reserved: true, at: "2026-01-01T00:00:00Z", prev_attempt: 0, prev_hw: 0, inputs: {slug: "ep-s01-a1", arb_launch: "arb:x"}}}' \
           '.slices.S01 = {status: "launching", attempt: 1, launch: {slug: "ep-s01-a1", token: "arb:00000000-0000-4000-8000-0000000000aa", spawner: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", reserved: true, at: "2026-01-01T00:00:00Z", prev_attempt: 0, prev_hw: 0, inputs: {slug: "ep-s01-a1", arb_launch: "arb:00000000-0000-4000-8000-0000000000bb"}}}' \
           '.slices.S01 = {status: "launching", attempt: 1, launch: {slug: "ep-s01-a1", token: "arb:00000000-0000-4000-8000-0000000000aa", spawner: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", reserved: true, at: "2026-01-01T00:00:00Z", prev_attempt: "0", prev_hw: 0, inputs: {slug: "ep-s01-a1", arb_launch: "arb:00000000-0000-4000-8000-0000000000aa"}}}' \
           '.fences = false' '.leftovers = false' \
           '.slices.S01 = {status: "approved", attempt: 1, pr: 1000000000}' \
           '.slices.PLANS = {status: "pending", attempt: 0}'; do
    rm -rf "$ER"; route_state 3 "$(good_approval 3)"
    jq -c "$f" "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
    cp "$ER/state.json" "$T/before"
    route
    [ "$status" -ne 0 ] || { echo "routed: $f" >&3; false; }
    cmp "$T/before" "$ER/state.json"
  done
  # A nine-digit PR is a PR.
  rm -rf "$ER"; route_state 3 "$(good_approval 3)"
  jq -c '.slices.S01 = {status: "approved", attempt: 1, pr: 999999999}' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  route
  [ "$status" -eq 0 ]
}

@test "the shared validator: merge intent transitions, a missing approval key, and work in flight with no approval fail route alike" {
  H=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
  B="id: \"m-00000000-0000-4000-8000-0000000000f0\", at: \"2026-12-04T10:00:00Z\", text: \"x\", pr: 81, head: \"$H\""
  for f in "del(.approval)" \
           ".slices.S01 = {status: \"approved\", attempt: 1, pr: 81, head: \"$H\", merging: {$B, sent: false, answered: true}}" \
           ".slices.S01 = {status: \"approved\", attempt: 1, pr: 81, head: \"$H\", merging: {$B, sent: true, merged: \"$H\"}}" \
           ".slices.S01 = {status: \"approved\", attempt: 1, pr: 81, head: \"$H\", merging: {$B, sent: false, unsettled: \"unresolved\"}}" \
           ".approval = null | .slices.S01 = {status: \"running\", attempt: 1, child: \"cccccccc-cccc-4ccc-8ccc-cccccccccccc\"}" \
           ".approval = null | .slices.S01 = {status: \"approved\", attempt: 1, pr: 81, head: \"$H\", merging: {$B, sent: true}}" \
           ".slices.S01 = {status: \"failed\", attempt: 1, open_prs: [\"81\"]}" \
           ".discovery = [{branch: \"arb/x\", child: \"nope\", slice: \"S01\", generation: 1, since: \"2026-01-01T00:00:00Z\"}]" \
           ".discovery = [{branch: \"arb/x\", child: \"cccccccc-cccc-4ccc-8ccc-cccccccccccc\", slice: \"S01\", generation: 1, since: \"2026-99-99T00:00:00Z\"}]" \
           ".plans = {status: \"merged\", merging: {$B, sent: true}}" \
           ".plans = {status: \"merge_abandoned\", merging: {$B, sent: true, answered: true}}" \
           ".slices.S01 = {status: \"merged\", attempt: 1, pr: 81, head: \"$H\", merging: {$B, sent: true}}"; do
    rm -rf "$ER"; route_state 3 "$(good_approval 3)"
    jq -c "$f" "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
    cp "$ER/state.json" "$T/before"
    route
    [ "$status" -ne 0 ] || { echo "routed: $f" >&3; false; }
    cmp "$T/before" "$ER/state.json"
  done
  # The legal shapes: an answered merge with its SHA, a fresh unsent intent,
  # a drained unapproved generation, a recorded discovery.
  for f in ".slices.S01 = {status: \"approved\", attempt: 1, pr: 81, head: \"$H\", merging: {$B, sent: true, answered: true, merged: \"$H\"}}" \
           ".slices.S01 = {status: \"approved\", attempt: 1, pr: 81, head: \"$H\", merging: {$B, sent: false}}" \
           ".approval = null | .slices.S01 = {status: \"failed\", attempt: 1, open_prs: [81]}" \
           ".discovery = [{branch: \"arb/x\", child: \"cccccccc-cccc-4ccc-8ccc-cccccccccccc\", slice: \"S01\", generation: 1, since: \"2026-01-01T00:00:00Z\"}]"; do
    rm -rf "$ER"; route_state 3 "$(good_approval 3)"
    jq -c "$f" "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
    route
    [ "$status" -eq 0 ] || { echo "refused: $f: $stderr" >&3; false; }
  done
}

@test "route: a replan request far larger than one argument is classified from its generation alone" {
  route_state 3 "$(good_approval 3)"
  mkdir -p "$ER/requests"
  python3 -c 'import json; print(json.dumps({"action": "replan", "generation": 3, "note": "x" * 300000}))' > "$ER/requests/big.json"
  route
  [ "$status" -eq 0 ] || { echo "$stderr" >&3; false; }
  [ "$(jq -c '[.generation, [.consumed[] | "\(.id):\(.result)"]]' "$ER/state.json")" = '[4,["big:applied"]]' ]
  # A generation that is itself huge is invalid, never an argument.
  route_state 3 "$(good_approval 3)"; rm -rf "$ER/requests"; mkdir -p "$ER/requests"
  python3 -c 'print("{\"action\": \"replan\", \"generation\": \"" + "9" * 300000 + "\"}")' > "$ER/requests/big2.json"
  route
  [ "$status" -eq 0 ] || { echo "$stderr" >&3; false; }
  [ "$(jq -c '[.generation, [.consumed[] | "\(.id):\(.result)"]]' "$ER/state.json")" = '[3,["big2:invalid"]]' ]
}

@test "route: a replan carries a slice's and an ambiguous fence's open PRs into their leftovers" {
  route_state 3 "$(good_approval 3)"
  jq -c '.slices.S01 = {status: "failed", attempt: 1, observed_pr: 81, open_prs: [82]}
    | .fences = [{slice: "S01", generation: 3, attempt: 1, slug: "ep-s01-a1", token: "arb:00000000-0000-4000-8000-0000000000aa",
      spawner: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", reserved: true, open: true, child: null, at: "2026-01-01T00:00:00Z",
      children: ["cccccccc-cccc-4ccc-8ccc-cccccccccccc", "dddddddd-dddd-4ddd-8ddd-dddddddddddd"], prs: [], open_prs: [84]}]' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  replan w1 '{"action": "replan", "generation": 3}'
  route
  [ "$status" -eq 0 ] || { echo "$stderr" >&3; false; }
  [ "$(jq -c '[.leftovers[] | [.status, .open_prs]]' "$ER/state.json")" = '[["failed",[82]],["fenced",[84]]]' ]
}

@test "approve: a generated approval the shared validator would refuse is never committed" {
  check
  rec="$(ls "$ER"/checks/*/*.json | head -1)"
  # A dependency on a slice the approval does not hold: only the approval
  # validator (the one --cycle and --route use) sees it.
  jq -c '.slices[0].depends_on = ["S99"]' "$rec" > "$T/r" && mv "$T/r" "$rec"
  CHECK="$(printf '%s' "$CHECK" | jq -c '.slices[0].depends_on = ["S99"]')"
  approve
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"would not be valid"* ]]
  [ ! -e "$ER/state.json" ]
}

@test "route: a request replaced after it was classified is applied as classified (one read)" {
  route_state 3 "$(good_approval 3)"
  jq -c '.slices.S01 = {status: "running", attempt: 1, child: "cccccccc-cccc-4ccc-8ccc-cccccccccccc"}' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  replan old '{"action": "replan", "generation": 2}'
  real="$(command -v jq)"; mkdir -p "$T/wrap"
  {
    printf '#!/bin/sh\n"%s" "$@"; rc=$?\n' "$real"
    printf 'case "$*" in *"-r --argjson g"*) printf %%s %s > "%s" ;; esac\n' "'{\"action\": \"replan\", \"generation\": 3}'" "$ER/requests/old.json"
    printf 'exit $rc\n'
  } > "$T/wrap/jq"
  chmod +x "$T/wrap/jq"
  PATH="$T/wrap:$PATH" route
  [ "$status" -eq 0 ]
  [ "$(jq -r .generation "$ER/requests/old.json")" = 3 ]
  [ "$(jq -c '[.generation, .slices.S01.status, [.consumed[] | "\(.id):\(.result)"]]' "$ER/state.json")" = '[3,"running",["old:stale"]]' ]
}

@test "route: an ambiguous fence's observed PRs go into its leftover" {
  route_state 3 "$(good_approval 3)"
  jq -c '.fences = [{slice: "S01", generation: 3, attempt: 1, slug: "ep-s01-a1", token: "arb:00000000-0000-4000-8000-0000000000aa",
      spawner: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", reserved: true, open: true, child: null, at: "2026-01-01T00:00:00Z",
      children: ["cccccccc-cccc-4ccc-8ccc-cccccccccccc", "dddddddd-dddd-4ddd-8ddd-dddddddddddd"],
      prs: [{child: "cccccccc-cccc-4ccc-8ccc-cccccccccccc", pr: 81}]}]' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  replan w1 '{"action": "replan", "generation": 3}'
  route
  [ "$status" -eq 0 ]
  [ "$(jq -c '[.leftovers[] | select(.status == "fenced") | .prs[].pr]' "$ER/state.json")" = '[81]' ]
  [ "$(printf '%s' "$output" | jq -c '[.leftovers[]? | .prs[]?.pr]')" = '[81]' ]
}

@test "route: a fenced leftover is brought up to date at the next replan with the evidence its fence gained (R3)" {
  route_state 3 "$(good_approval 3)"
  jq -c '.fences = [{slice: "S01", generation: 3, attempt: 1, slug: "ep-s01-a1", token: "arb:00000000-0000-4000-8000-0000000000aa",
      spawner: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", reserved: true, open: true, child: null, at: "2026-01-01T00:00:00Z",
      children: ["cccccccc-cccc-4ccc-8ccc-cccccccccccc", "dddddddd-dddd-4ddd-8ddd-dddddddddddd"], prs: []}]' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  replan w1 '{"action": "replan", "generation": 3}'
  route
  [ "$(jq -c '[.leftovers[] | select(.status == "fenced") | .prs]' "$ER/state.json")" = '[[]]' ]
  # Generation 4 is approved; the cycle then saw child C open PR 81.
  good_approval 4 > "$ER/plans/g4.json"
  jq -c '.approval = "plans/g4.json" | .slices = {S01: {status: "pending", attempt: 0}}
         | .fences[0].prs = [{child: "cccccccc-cccc-4ccc-8ccc-cccccccccccc", pr: 81}]' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  replan w2 '{"action": "replan", "generation": 4}'
  route
  [ "$status" -eq 0 ]
  [ "$(jq -c '[.leftovers[] | select(.status == "fenced") | [.generation, .token, (.prs | map(.pr))]]' "$ER/state.json")" = \
    '[[3,"arb:00000000-0000-4000-8000-0000000000aa",[81]]]' ]
  [ "$(printf '%s' "$output" | jq -c '[.leftovers[] | select(.status == "fenced") | .prs[].pr]')" = '[81]' ]
}

@test "route: S9, a committed state without its identity, or whose slices are not the approval's, fails" {
  route_state 3 "$(good_approval 3)"
  cp "$ER/state.json" "$T/good"
  for f in 'del(.identity)' '.slices = {}' '.slices.S02 = .slices.S01'; do
    jq -c "$f" "$T/good" > "$ER/state.json"
    route
    [ "$status" -ne 0 ] || { echo "$f: $output" >&3; false; }
  done
  cp "$T/good" "$ER/state.json"
  route
  [ "$status" -eq 0 ]
}
