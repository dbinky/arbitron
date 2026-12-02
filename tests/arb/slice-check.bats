#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers

# A base repo defines Existing (Go) and existingTs (TS); plans/ holds S01.
setup() {
  arb_setup
  mkrepo "$T/w"
  mkdir -p "$T/w/domain/thing" "$T/w/dashboard/src"
  printf 'package thing\n\ntype Existing struct{}\n\nfunc (e Existing) Method() {}\n\nfunc Helper[T any](t T) {}\n\nconst (\n\tLimit = 3\n)\n' > "$T/w/domain/thing/thing.go"
  printf 'export function existingTs() {}\n' > "$T/w/dashboard/src/x.ts"
  git -C "$T/w" add -A
  git -C "$T/w" commit -q -m base
  BASE="$(git -C "$T/w" rev-parse HEAD)"
  mkdir -p "$T/plans"
  cat > "$T/plans/S01.md" <<'EOF'
---
slice: S01-registry
depends_on: []
root_test: TestRegistry_Root
scope_paths: [adapter/runner/]
produces:
  - RunnerRegistry
  - "NewRegistry"
consumes: []
---
EOF
}

# plan <front-matter-overrides...> writes $T/plan.md from a good template; the
# body is read from $BODY when set.
write_plan() {
  local fm="$1"
  {
    printf -- '---\n%s\n---\n\n# Slice\n\n' "$fm"
    if [ -n "${BODY:-}" ]; then printf '%s\n' "$BODY"; else cat <<'EOF'
## Task 1: build the dispatcher
- [ ] write adapter/runner:TestDispatch_Root driving Dispatcher from the HTTP entry point
- [ ] make it pass
- [n/a] migrate (no schema change)

## Task 2: wire it
- [x] construct in cmd/arbitron
EOF
    fi
  } > "$T/plan.md"
}

GOOD_FM='slice: S02-dispatch
title: Dispatch
depends_on: [S01-registry]
root_test: adapter/runner:TestDispatch_Root
entry_point: Dispatcher
scope_paths: [adapter/runner/, cmd/arbitron/]
produces: [Dispatcher]
consumes: [RunnerRegistry, thing.Existing, Method, Helper, Limit, existingTs, Dispatcher]'

check() {
  run_lib slice-check.sh "$(jq -nc --arg p "$T/plan.md" --arg d "$T/plans" --arg w "$T/w" --arg b "$BASE" \
    '{plan_file:$p, plans_dir:$d, work_dir:$w, base_sha:$b}' | jq -c "${1:-.}")"
}

rules() { j '[.violations[].rule] | unique | join(",")'; }

# --- Happy path

@test "a good plan passes with every consumed name resolved" {
  write_plan "$GOOD_FM"
  check
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = pass ]
  [ "$(j .slice)" = S02-dispatch ]
  [ "$(j .task_count)" = 2 ]
  [ "$(j '.violations | length')" = 0 ]
  [ "$(j '.consumes_resolved | map(.name + "=" + .via) | join(" ")')" = "RunnerRegistry=dep:S01-registry thing.Existing=base Method=base Helper=base Limit=base existingTs=base Dispatcher=own" ]
}

@test "task step counts are reported" {
  write_plan "$GOOD_FM"
  check
  [ "$(j '.tasks[0] | [.real_steps, .na_steps] | map(tostring) | join(" ")')" = "2 1" ]
  [ "$(j '.tasks[1].real_steps')" = 1 ]
}

@test "the block-list and quoted forms of front matter parse" {
  write_plan 'slice: "S02-dispatch"
depends_on:
  - S01-registry
root_test:
  - adapter/runner:TestDispatch_Root
entry_point: thing.Existing
scope_paths:
  - '"'"'adapter/runner/'"'"'
consumes:
  - RunnerRegistry'
  check
  [ "$(j .verdict)" = pass ]
  [ "$(j '.depends_on | join(",")')" = S01-registry ]
}

@test "the tier and R3 area count come from scope_paths" {
  write_plan "$GOOD_FM"
  check
  [ "$(j .tier)" = R2 ]
  [ "$(j .r3_areas)" = 0 ]
}

# --- Rule 1: vertical (root test)

@test "rule 1: no root_test rejects" {
  write_plan "$(printf '%s\n' "$GOOD_FM" | grep -v '^root_test')"
  check
  [ "$(j .verdict)" = reject ]
  [ "$(rules)" = 1 ]
}

@test "rule 1: a root test that is not a Go test name rejects" {
  write_plan "$(printf '%s\n' "$GOOD_FM" | sed 's/^root_test: .*/root_test: dispatchWorks/')"
  check
  [ "$(rules)" = 1 ]
}

@test "rule 1: a root test no task mentions rejects" {
  write_plan "$(printf '%s\n' "$GOOD_FM" | sed 's|^root_test: .*|root_test: adapter/runner:TestOther_Root|')"
  check
  [ "$(rules)" = 1 ]
}

# --- Rule 2: small

@test "rule 2: more than 8 tasks rejects; exactly 8 passes" {
  BODY="$(for i in 1 2 3 4 5 6 7 8; do printf '## Task %s\n- [ ] adapter/runner:TestDispatch_Root step\n\n' "$i"; done)"
  write_plan "$GOOD_FM"
  check
  [ "$(j .verdict)" = pass ]
  BODY="$BODY$(printf '\n## Task 9\n- [ ] more\n')"
  write_plan "$GOOD_FM"
  check
  [ "$(rules)" = 2 ]
}

@test "rule 2: max_tasks can be lowered by input" {
  write_plan "$GOOD_FM"
  check '.max_tasks = 1'
  [ "$(rules)" = 2 ]
}

@test "rule 2: two R3 areas reject, one passes" {
  write_plan "$(printf '%s\n' "$GOOD_FM" | sed 's|^scope_paths: .*|scope_paths: [domain/engine/, adapter/runner/]|')"
  check
  [ "$(j .verdict)" = pass ]
  [ "$(j .r3_areas)" = 1 ]
  write_plan "$(printf '%s\n' "$GOOD_FM" | sed 's|^scope_paths: .*|scope_paths: [domain/engine/, adapter/sqlite/migrations/, adapter/runner/]|')"
  check
  [ "$(rules)" = 2 ]
}

@test "rule 2: missing scope_paths rejects" {
  write_plan "$(printf '%s\n' "$GOOD_FM" | grep -v '^scope_paths')"
  check
  [ "$(rules)" = 2 ]
}

# --- Rule 3: producers first

@test "rule 3: a consumed name nobody produces rejects, naming it" {
  write_plan "$(printf '%s\n' "$GOOD_FM" | sed 's/^consumes: .*/consumes: [Ghost]/')"
  check
  [ "$(rules)" = 3 ]
  [[ "$(j '.violations[0].detail')" == *Ghost* ]]
}

@test "rule 3: a producer from a slice not in depends_on does not count" {
  write_plan "$(printf '%s\n' "$GOOD_FM" | sed 's/^depends_on: .*/depends_on: []/')"
  check
  [ "$(rules)" = 3 ]
}

@test "rule 3: a depends_on slice with no plan rejects" {
  write_plan "$(printf '%s\n' "$GOOD_FM" | sed 's/^depends_on: .*/depends_on: [S01-registry, S09-missing]/')"
  check
  [ "$(rules)" = 3 ]
  [[ "$(j '.violations[0].detail')" == *S09-missing* ]]
}

@test "rule 3: a slice depending on itself rejects" {
  write_plan "$(printf '%s\n' "$GOOD_FM" | sed 's/^depends_on: .*/depends_on: [S01-registry, S02-dispatch]/')"
  check
  [ "$(rules)" = 3 ]
}

@test "rule 3: a name only used in a test file on base does not count" {
  printf 'package thing\n\nfunc TestOnly() {}\n' > "$T/w/domain/thing/x_test.go"
  git -C "$T/w" add -A; git -C "$T/w" commit -q -m t
  BASE="$(git -C "$T/w" rev-parse HEAD)"
  write_plan "$(printf '%s\n' "$GOOD_FM" | sed 's/^consumes: .*/consumes: [TestOnly]/')"
  check
  [ "$(rules)" = 3 ]
}

@test "rule 3: a name merely mentioned on base (not defined) does not count" {
  printf 'package thing\n\n// Mentioned is just a word here\nvar _ = Existing{}\n' > "$T/w/domain/thing/y.go"
  git -C "$T/w" add -A; git -C "$T/w" commit -q -m t
  BASE="$(git -C "$T/w" rev-parse HEAD)"
  write_plan "$(printf '%s\n' "$GOOD_FM" | sed 's/^consumes: .*/consumes: [Mentioned]/')"
  check
  [ "$(rules)" = 3 ]
}

@test "rule 3: without work_dir, a name not produced by a dependency rejects" {
  write_plan "$(printf '%s\n' "$GOOD_FM" | sed 's/^consumes: .*/consumes: [Existing]/')"
  check 'del(.work_dir)'
  [ "$(rules)" = 3 ]
}

@test "rule 3: no consumes needs no work_dir" {
  write_plan "$(printf '%s\n' "$GOOD_FM" | sed 's/^consumes: .*/consumes: []/')"
  check 'del(.work_dir) | del(.base_sha)'
  [ "$(j .verdict)" = pass ]
}

# --- Rule 4: real steps

@test "rule 4: a task with no steps rejects" {
  BODY='## Task 1
- [ ] adapter/runner:TestDispatch_Root

## Task 2
Just prose, no boxes.'
  write_plan "$GOOD_FM"
  check
  [ "$(rules)" = 4 ]
}

@test "rule 4: a task with only - [n/a] steps rejects" {
  BODY='## Task 1
- [ ] adapter/runner:TestDispatch_Root

## Task 2
- [n/a] nothing'
  write_plan "$GOOD_FM"
  check
  [ "$(rules)" = 4 ]
}

@test "rule 4: a malformed checkbox rejects" {
  for box in '[N/A]' '[-]' '[na]' '[ x]'; do
    BODY="## Task 1
- [ ] adapter/runner:TestDispatch_Root
- $box odd"
    write_plan "$GOOD_FM"
    check
    [ "$(rules)" = 4 ]
  done
}

@test "rule 4: a plan with no tasks rejects" {
  BODY='Mentions TestDispatch_Root but has no tasks.'
  write_plan "$GOOD_FM"
  check
  [ "$(j .task_count)" = 0 ]
  [[ "$(rules)" == *4* ]]
}

# --- Rule 5: gaps halt

@test "rule 5: a GAP: line halts the slice" {
  BODY='## Task 1
- [ ] adapter/runner:TestDispatch_Root
GAP: the handoff owner is not specified'
  write_plan "$GOOD_FM"
  check
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = halt ]
  [ "$(j '.halts[0].kind')" = GAP ]
  [ "$(j '.halts[0].line')" = 16 ]
}

@test "rule 5: bulleted and indented DECISION: lines halt too" {
  BODY='## Task 1
- [ ] adapter/runner:TestDispatch_Root
  - DECISION: A or B?'
  write_plan "$GOOD_FM"
  check
  [ "$(j .verdict)" = halt ]
  [ "$(j '.halts[0].kind')" = DECISION ]
}

@test "rule 5: NOTE: lines and mid-line mentions do not halt" {
  BODY='## Task 1
- [ ] adapter/runner:TestDispatch_Root, and record any `GAP:` you find
NOTE: a non-blocking observation'
  write_plan "$GOOD_FM"
  check
  [ "$(j .verdict)" = pass ]
}

@test "rule 5: halt wins over reject, and violations are still listed" {
  BODY='GAP: nothing planned'
  write_plan "$GOOD_FM"
  check
  [ "$(j .verdict)" = halt ]
  [ "$(j '.violations | length')" -gt 0 ]
}

# --- Format and errors

@test "a plan without front matter rejects" {
  printf '# no front matter\n## Task 1\n- [ ] x\n' > "$T/plan.md"
  check
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = reject ]
  [[ "$(rules)" == *format* ]]
}

@test "unterminated front matter rejects" {
  printf -- '---\nslice: S1\n## Task 1\n- [ ] x\n' > "$T/plan.md"
  check
  [[ "$(rules)" == *format* ]]
}

@test "a plan without a slice id rejects" {
  write_plan "$(printf '%s\n' "$GOOD_FM" | grep -v '^slice:')"
  check
  [[ "$(rules)" == *format* ]]
}

@test "missing or unreadable plan_file exits 2" {
  run_lib slice-check.sh '{}'
  [ "$status" -eq 2 ]
  run_lib slice-check.sh "$(jq -nc --arg p "$T/none.md" '{plan_file:$p}')"
  [ "$status" -eq 2 ]
  run_lib slice-check.sh '{"plan_file":"rel.md"}'
  [ "$status" -eq 2 ]
}

@test "a bad base_sha exits 2" {
  write_plan "$GOOD_FM"
  check '.base_sha = "nope"'
  [ "$status" -eq 2 ]
}

@test "non-JSON stdin exits 2" {
  run_lib slice-check.sh 'x'
  [ "$status" -eq 2 ]
}

@test "stdout is one JSON object" {
  write_plan "$GOOD_FM"
  check
  [ "$(printf '%s' "$output" | jq -s length)" = 1 ]
}

# --- PR #22 review: the root test is bound to its package and entry point,
# and a scope prefix counts every R3 area it can reach

@test "rule 1: a bare test name without its package dir rejects" {
  write_plan "$(printf '%s\n' "$GOOD_FM" | sed 's|^root_test: .*|root_test: TestDispatch_Root|')"
  check
  [ "$(rules)" = 1 ]
}

@test "rule 1: a root test named only in prose, not in a step, rejects" {
  BODY='Drives adapter/runner:TestDispatch_Root through Dispatcher.

## Task 1: adapter/runner:TestDispatch_Root
- [ ] build it'
  write_plan "$GOOD_FM"
  check
  [ "$(rules)" = 1 ]
}

@test "rule 1: a longer test name containing the root test does not count" {
  BODY='## Task 1
- [ ] write adapter/runner:TestDispatch_RootX driving Dispatcher'
  write_plan "$GOOD_FM"
  check
  [ "$(rules)" = 1 ]
}

@test "rule 1: a root test whose package is outside scope_paths rejects" {
  BODY='## Task 1
- [ ] write domain/thing:TestDispatch_Root driving Dispatcher'
  write_plan "$(printf '%s\n' "$GOOD_FM" | sed 's|^root_test: .*|root_test: domain/thing:TestDispatch_Root|')"
  check
  [ "$(rules)" = 1 ]
  [[ "$(j '.violations[0].detail')" == *scope* ]]
}

@test "rule 1: a missing entry_point rejects" {
  write_plan "$(printf '%s\n' "$GOOD_FM" | grep -v '^entry_point')"
  check
  [ "$(rules)" = 1 ]
}

@test "rule 1: an entry_point nobody produces and base does not define rejects" {
  write_plan "$(printf '%s\n' "$GOOD_FM" | sed 's|^entry_point: .*|entry_point: Phantom|')"
  check
  [ "$(rules)" = 1 ]
  [[ "$(j '.violations[0].detail')" == *Phantom* ]]
}

@test "rule 2: a broad scope prefix that reaches two R3 areas rejects" {
  write_plan "$(printf '%s\n' "$GOOD_FM" | sed 's|^scope_paths: .*|scope_paths: [adapter/]|')"
  check
  [ "$(rules)" = 2 ]
  [ "$(j .r3_areas)" -ge 2 ]
}

@test "rule 2: files on base under a scope prefix are classified" {
  mkdir -p "$T/w/adapter/runner"
  printf 'package runner\n' > "$T/w/adapter/runner/env.go"
  git -C "$T/w" add -A
  git -C "$T/w" commit -q -m env
  BASE="$(git -C "$T/w" rev-parse HEAD)"
  write_plan "$(printf '%s\n' "$GOOD_FM" | sed 's|^scope_paths: .*|scope_paths: [adapter/runner/, domain/engine/]|')"
  check
  [ "$(rules)" = 2 ]
  [ "$(j '.r3_area_names | join(",")')" = "credentials,engine" ]
}

@test "the output binds the approved plan: root tests with packages, entry point, plan path and blob id" {
  write_plan "$GOOD_FM"
  check
  [ "$(j .verdict)" = pass ]
  [ "$(j '.root_tests | tojson')" = '[{"dir":"adapter/runner","name":"TestDispatch_Root"}]' ]
  [ "$(j .entry_point)" = Dispatcher ]
  [ "$(j .plan_file)" = "$T/plan.md" ]
  [ "$(j .plan_hash)" = "$(git hash-object "$T/plan.md")" ]
}
