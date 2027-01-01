#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers

# A base repo defines Existing (Go) and existingTs (TS); plans/ holds S01.
setup() {
  arb_setup
  W="$T/ws/w"
  mkdir -p "$T/ws"
  export ARB_TRUSTED_ROOT="$T/trusted"
  mkrepo "$W"
  mkdir -p "$W/domain/thing" "$W/dashboard/src"
  printf 'package thing\n\ntype Existing struct{}\n\nfunc (e Existing) Method() {}\n\nfunc Helper[T any](t T) {}\n\nconst (\n\tLimit = 3\n)\n' > "$W/domain/thing/thing.go"
  printf 'export function existingTs() {}\n' > "$W/dashboard/src/x.ts"
  git -C "$W" add -A
  git -C "$W" commit -q -m base
  BASE="$(git -C "$W" rev-parse HEAD)"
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

# The init output (key "init") is TRUSTED: the base comes from it alone.
check() {
  run_lib slice-check.sh "$(jq -nc --arg p "$T/plan.md" --arg d "$T/plans" --arg w "$W" --arg ws "$T/ws" --arg b "$BASE" \
    '{plan_file:$p, plans_dir:$d,
      init: {work_dir:$w, workspace:$ws, base_sha:$b, target:"main", branch:"arb/x", run_id:"run-0001",
             repo_url:"file:///nonexistent.git"}}' | jq -c "${1:-.}")" --init-key init
}

PLANREC() { printf '%s/trusted/evidence/run-0001/plan' "$T"; }
sha256() { if command -v sha256sum >/dev/null; then sha256sum "$1" | cut -d' ' -f1; else shasum -a 256 "$1" | cut -d' ' -f1; fi; }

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
  printf 'package thing\n\nfunc TestOnly() {}\n' > "$W/domain/thing/x_test.go"
  git -C "$W" add -A; git -C "$W" commit -q -m t
  BASE="$(git -C "$W" rev-parse HEAD)"
  write_plan "$(printf '%s\n' "$GOOD_FM" | sed 's/^consumes: .*/consumes: [TestOnly]/')"
  check
  [ "$(rules)" = 3 ]
}

@test "rule 3: a name merely mentioned on base (not defined) does not count" {
  printf 'package thing\n\n// Mentioned is just a word here\nvar _ = Existing{}\n' > "$W/domain/thing/y.go"
  git -C "$W" add -A; git -C "$W" commit -q -m t
  BASE="$(git -C "$W" rev-parse HEAD)"
  write_plan "$(printf '%s\n' "$GOOD_FM" | sed 's/^consumes: .*/consumes: [Mentioned]/')"
  check
  [ "$(rules)" = 3 ]
}

@test "rule 3: work_dir and base_sha on stdin are ignored: names resolve on the init base" {
  printf 'package thing\n\nfunc Later() {}\n' > "$W/domain/thing/later.go"
  git -C "$W" add -A; git -C "$W" commit -q -m later
  write_plan "$(printf '%s\n' "$GOOD_FM" | sed 's/^consumes: .*/consumes: [Later]/')"
  check ".work_dir = \"$W\" | .base_sha = \"$(git -C "$W" rev-parse HEAD)\""
  [ "$status" -eq 0 ]
  [ "$(rules)" = 3 ]
}

@test "a broken trusted repo fails closed (exit 1), never an empty scope" {
  write_plan "$(printf '%s\n' "$GOOD_FM" | sed 's|^scope_paths: .*|scope_paths: [domain/]|')"
  check
  [ "$status" -eq 0 ]
  tree="$(git -C "$W" rev-parse "$BASE:domain")"
  obj="$T/trusted/repos/run-0001/.git/objects/${tree:0:2}/${tree:2}"
  [ -f "$obj" ]
  rm -f "$obj"
  check
  [ "$status" -eq 1 ]
  [ -z "$output" ]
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

@test "a plan over 2 MiB is never approved" {
  write_plan "$GOOD_FM"
  head -c 2097152 /dev/zero | tr '\000' 'a' >> "$T/plan.md"
  check
  [ "$(j .verdict)" = reject ]
  [[ "$(j '[.violations[] | select(.rule == "format") | .detail] | join(";")')" == *"over 2 MiB"* ]]
}

@test "a plan holding a NUL byte is never approved" {
  write_plan "$GOOD_FM"
  printf 'prose\000more\n' >> "$T/plan.md"
  check
  [ "$(j .verdict)" = reject ]
  [[ "$(j '[.violations[] | select(.rule == "format") | .detail] | join(";")')" == *"NUL"* ]]
}

@test "a long task heading with no step is a structured reject, not an argument-size crash" {
  BODY="$(printf '## Task %s\n\nprose only\n' "$(head -c 200000 /dev/zero | tr '\000' 'h')")" write_plan "$GOOD_FM"
  check
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = reject ]
  [ "$(j '[.violations[] | select(.rule == "4") | .detail | length] | max')" -le 500 ]
}

@test "a plan_file with a dot, dot-dot or empty component exits 2" {
  write_plan "$GOOD_FM"
  check ".plan_file = \"$T/./plan.md\""
  [ "$status" -eq 2 ]
  check ".plan_file = \"$T//plan.md\""
  [ "$status" -eq 2 ]
  check ".plan_file = \"$T/plans/../plan.md\""
  [ "$status" -eq 2 ]
}

@test "the same bytes at a second path are rejected and leave the first record alone" {
  write_plan "$GOOD_FM"
  check
  local h; h="$(j .plan_sha256)"
  local rec="$T/trusted/evidence/run-0001/plan/$h.json"
  [ "$(jq -r .plan_file "$rec")" = "$T/plan.md" ]
  cp "$T/plan.md" "$T/plan2.md"
  check ".plan_file = \"$T/plan2.md\""
  [ "$(j .verdict)" = reject ]
  [[ "$(j '[.violations[].detail] | join(";")')" == *"already recorded"* ]]
  [ "$(jq -r .plan_file "$rec")" = "$T/plan.md" ]
  [ "$(jq -r .verdict "$rec")" = pass ]
  # The first path itself still checks clean.
  check
  [ "$(j .verdict)" = pass ]
}

@test "a rejected plan reserves no path: the same bytes may pass at another" {
  write_plan "$GOOD_FM"
  check
  local h; h="$(j .plan_sha256)"
  local rec="$T/trusted/evidence/run-0001/plan/$h.json"
  jq '.verdict = "reject"' "$rec" > "$rec.new" && mv "$rec.new" "$rec"
  cp "$T/plan.md" "$T/plan2.md"
  check ".plan_file = \"$T/plan2.md\""
  [ "$(j .verdict)" = pass ]
  [ "$(jq -r .plan_file "$rec")" = "$T/plan2.md" ]
}

@test "a plan_file with a control character exits 2 before any shell use" {
  write_plan "$GOOD_FM"
  check ".plan_file = \"$T/plan.md\\n\""
  [ "$status" -eq 2 ]
  check ".plan_file = \"$T/plan.md\\u0000\""
  [ "$status" -eq 2 ]
  cp "$T/plan.md" "$T/pl	an.md"
  check ".plan_file = \"$T/pl\\tan.md\""
  [ "$status" -eq 2 ]
}

@test "a plan in the work tree must be inside its own scope_paths" {
  mkdir -p "$W/docs/slices"
  write_plan "$GOOD_FM"
  cp "$T/plan.md" "$W/docs/slices/S02.md"
  check ".plan_file = \"$W/docs/slices/S02.md\""
  [ "$(j .verdict)" = reject ]
  [[ "$(j '[.violations[] | select(.rule == "2") | .detail] | join(";")')" == *"outside scope_paths"* ]]
  write_plan "$(printf '%s\n' "$GOOD_FM" | sed 's|^scope_paths: \[\(.*\)\]$|scope_paths: [\1, docs/slices/S02.md]|')"
  grep -q 'docs/slices/S02.md' "$T/plan.md"
  cp "$T/plan.md" "$W/docs/slices/S02.md"
  check ".plan_file = \"$W/docs/slices/S02.md\""
  [[ "$(j '[.violations[].detail] | join(";")')" != *"outside scope_paths; add"* ]]
  # As the tamper gate matches: a directory entry covers it, a file-with-slash entry does not.
  for sc in 'docs/slices/' 'docs' 'docs/slices/S02.md/'; do
    write_plan "$(printf '%s\n' "$GOOD_FM" | sed "s|^scope_paths: \[\(.*\)\]\$|scope_paths: [\1, $sc]|")"
    cp "$T/plan.md" "$W/docs/slices/S02.md"
    check ".plan_file = \"$W/docs/slices/S02.md\""
    case "$sc" in
      */S02.md/) [[ "$(j '[.violations[].detail] | join(";")')" == *"outside scope_paths; add"* ]] ;;
      *) [[ "$(j '[.violations[].detail] | join(";")')" != *"outside scope_paths; add"* ]] ;;
    esac
  done
}

@test "missing or unreadable plan_file exits 2" {
  run_lib slice-check.sh '{}'
  [ "$status" -eq 2 ]
  run_lib slice-check.sh "$(jq -nc --arg p "$T/none.md" '{plan_file:$p}')"
  [ "$status" -eq 2 ]
  run_lib slice-check.sh '{"plan_file":"rel.md"}'
  [ "$status" -eq 2 ]
}

@test "an init base that is not a commit exits 2" {
  write_plan "$GOOD_FM"
  check '.init.base_sha = "0123456789012345678901234567890123456789"'
  [ "$status" -eq 2 ]
}

@test "no --init-key exits 2" {
  write_plan "$GOOD_FM"
  run_lib slice-check.sh "$(jq -nc --arg p "$T/plan.md" '{plan_file:$p}')"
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
  mkdir -p "$W/adapter/runner"
  printf 'package runner\n' > "$W/adapter/runner/env.go"
  git -C "$W" add -A
  git -C "$W" commit -q -m env
  BASE="$(git -C "$W" rev-parse HEAD)"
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

# --- PR #22 review round 2: a trusted record of one immutable plan copy

@test "rule 1: a root test named only in a step outside any task rejects" {
  BODY='- [ ] adapter/runner:TestDispatch_Root driving Dispatcher

## Task 1: build
- [ ] build it'
  write_plan "$GOOD_FM"
  check
  [ "$(rules)" = 1 ]
}

@test "rule 1: a root test in a step under a non-task heading rejects" {
  BODY='## Task 1: build
- [ ] build it

## Notes
- [ ] adapter/runner:TestDispatch_Root driving Dispatcher'
  write_plan "$GOOD_FM"
  check
  [ "$(rules)" = 1 ]
}

@test "the plan copy and the verdict are recorded under evidence/<run>/plan/<sha256>" {
  write_plan "$GOOD_FM"
  check
  [ "$(j .verdict)" = pass ]
  h="$(sha256 "$T/plan.md")"
  [ "$(j .plan_sha256)" = "$h" ]
  cmp "$(PLANREC)/$h.md" "$T/plan.md"
  [ "$(jq -r '[.verdict, .plan_sha256, .run_id, .base_sha] | join(" ")' "$(PLANREC)/$h.json")" = "pass $h run-0001 $BASE" ]
  [ "$(jq -c .root_tests "$(PLANREC)/$h.json")" = '[{"dir":"adapter/runner","name":"TestDispatch_Root"}]' ]
}

@test "a rejected plan is recorded with its reject verdict" {
  write_plan "$(printf '%s\n' "$GOOD_FM" | grep -v '^entry_point')"
  check
  h="$(sha256 "$T/plan.md")"
  [ "$(jq -r .verdict "$(PLANREC)/$h.json")" = reject ]
}

@test "the recorded copy is the bytes that were checked, even if the file changes later" {
  write_plan "$GOOD_FM"
  check
  h="$(j .plan_sha256)"
  printf 'tampered\n' >> "$T/plan.md"
  [ "$(sha256 "$(PLANREC)/$h.md")" = "$h" ]
}

# --- test_defect plans (decision 0066)

# defect_base: a base that is a Go module whose adapter/runner package
# defines the root test in r_test.go.
defect_base() {
  printf 'module example.com/m\n\ngo 1.25\n' > "$W/go.mod"
  mkdir -p "$W/adapter/runner"
  printf 'package runner\n\nfunc Dispatch() {}\n' > "$W/adapter/runner/r.go"
  printf 'package runner\n\nimport "testing"\n\nfunc TestDispatch_Root(t *testing.T) {}\n' > "$W/adapter/runner/r_test.go"
  git -C "$W" add -A
  git -C "$W" commit -q -m defect-base
  BASE="$(git -C "$W" rev-parse HEAD)"
}
DEFECT_FM="$GOOD_FM
test_defect: true"
detail() { j '[.violations[].detail] | join(" | ")'; }

@test "test_defect: true is recorded with its test file" {
  defect_base
  write_plan "$DEFECT_FM"
  check
  [ "$(j .verdict)" = pass ]
  [ "$(j .test_defect)" = true ]
  [ "$(j .test_file)" = adapter/runner/r_test.go ]
  rec="$(ls "$(PLANREC)"/*.json)"
  [ "$(jq -r .test_defect "$rec")" = true ]
  [ "$(jq -r .test_file "$rec")" = adapter/runner/r_test.go ]
}

@test "test_defect absent records false" {
  defect_base
  write_plan "$GOOD_FM"
  check
  [ "$(j .verdict)" = pass ]
  [ "$(j .test_defect)" = false ]
  [ -z "$(j .test_file)" ]
}

@test "test_defect value must be the bare word true" {
  defect_base
  for v in 'test_defect: yes' 'test_defect: "true"' 'test_defect: [true]' 'test_defect:
  - true' 'test_defect: true
test_defect: true'; do
    write_plan "$GOOD_FM
$v"
    check
    [ "$(j .verdict)" = reject ]
    [[ "$(detail)" == *"test_defect must be true"* ]]
  done
}

@test "test_defect needs exactly one root_test" {
  defect_base
  write_plan "$(printf '%s\n' "$DEFECT_FM" | sed 's|^root_test: .*|root_test: [adapter/runner:TestDispatch_Root, adapter/runner:TestOther]|')"
  check
  [ "$(j .verdict)" = reject ]
  [[ "$(detail)" == *"test_defect plans name exactly one root_test"* ]]
}

@test "test_defect root_test must be a top-level test" {
  defect_base
  write_plan "$(printf '%s\n' "$DEFECT_FM" | sed 's|^root_test: .*|root_test: adapter/runner:TestDispatch_Root/sub|')"
  check
  [ "$(j .verdict)" = reject ]
  [ "$(rules)" = 1 ]
}

@test "test_defect root_test package must be in the module" {
  defect_base
  # absent at the base
  write_plan "$(printf '%s\n' "$DEFECT_FM" | sed 's|adapter/runner:TestDispatch_Root|adapter/runner/none:TestDispatch_Root|')"
  BODY='## Task 1: fix
- [ ] run adapter/runner/none:TestDispatch_Root' write_plan "$(printf '%s\n' "$DEFECT_FM" | sed 's|^root_test: .*|root_test: adapter/runner/none:TestDispatch_Root|')"
  check
  [[ "$(detail)" == *"not a package of the module at the base"* ]]
  # no .go files directly in it
  mkdir -p "$W/adapter/runner/docs"; printf 'x\n' > "$W/adapter/runner/docs/README.md"
  # a nested module
  mkdir -p "$W/adapter/runner/sub"
  printf 'module example.com/other\n' > "$W/adapter/runner/sub/go.mod"
  printf 'package sub\n\nimport "testing"\n\nfunc TestDispatch_Root(t *testing.T) {}\n' > "$W/adapter/runner/sub/s_test.go"
  git -C "$W" add -A; git -C "$W" commit -q -m more; BASE="$(git -C "$W" rev-parse HEAD)"
  for d in adapter/runner/docs adapter/runner/sub; do
    BODY="## Task 1: fix
- [ ] run $d:TestDispatch_Root" write_plan "$(printf '%s\n' "$DEFECT_FM" | sed "s|^root_test: .*|root_test: $d:TestDispatch_Root|")"
    check
    [ "$(j .verdict)" = reject ]
    [[ "$(detail)" == *"not a package of the module at the base"* ]]
  done
}

@test "test_defect root_test must be defined in exactly one _test.go file" {
  defect_base
  printf 'package runner\n\nimport "testing"\n\nfunc TestDispatch_Root(t *testing.T) {}\n' > "$W/adapter/runner/r2_test.go"
  git -C "$W" add -A; git -C "$W" commit -q -m two; BASE="$(git -C "$W" rev-parse HEAD)"
  write_plan "$DEFECT_FM"
  check
  [ "$(j .verdict)" = reject ]
  [[ "$(detail)" == *"defined in exactly one _test.go file"* ]]
  git -C "$W" rm -q adapter/runner/r_test.go adapter/runner/r2_test.go; git -C "$W" commit -q -m none; BASE="$(git -C "$W" rev-parse HEAD)"
  write_plan "$DEFECT_FM"
  check
  [ "$(j .verdict)" = reject ]
  [[ "$(detail)" == *"defined in exactly one _test.go file"* ]]
}

@test "test_defect needs a base that is a Go module" {
  defect_base
  git -C "$W" rm -q go.mod; git -C "$W" commit -q -m nomod; BASE="$(git -C "$W" rev-parse HEAD)"
  write_plan "$DEFECT_FM"
  check
  [ "$(j .verdict)" = reject ]
  [[ "$(detail)" == *"not a package of the module at the base"* ]]
}

@test "test_defect counts only files directly in the package" {
  defect_base
  mkdir -p "$W/adapter/runner/inner"
  git -C "$W" mv adapter/runner/r_test.go adapter/runner/inner/r_test.go
  git -C "$W" commit -q -m moved; BASE="$(git -C "$W" rev-parse HEAD)"
  write_plan "$DEFECT_FM"
  check
  [ "$(j .verdict)" = reject ]
  [[ "$(detail)" == *"defined in exactly one _test.go file"* ]]
}

@test "a plain plan's record carries an empty test_file, so templates resolve" {
  write_plan "$GOOD_FM"
  check
  [ "$status" -eq 0 ]
  [ "$(j .test_defect)" = false ]
  [ "$(j '.test_file | type')" = string ]
  [ -z "$(j .test_file)" ]
}

@test "a root_test declared twice is a violation" {
  defect_base
  write_plan "$(printf '%s\nroot_test: adapter/runner:TestOther' "$DEFECT_FM")"
  check
  [ "$(j .verdict)" = reject ]
  [[ "$(detail)" == *"root_test is declared more than once"* ]]
  write_plan "$(printf '%s\nroot_test:\n  - adapter/runner:TestOther' "$DEFECT_FM")"
  check
  [ "$(j .verdict)" = reject ]
  [[ "$(detail)" == *"root_test is declared more than once"* ]]
}

@test "a front-matter _dup key cannot clear the duplicate root_test violation" {
  defect_base
  write_plan "$(printf '%s\nroot_test: adapter/runner:TestOther\n_dup: []' "$DEFECT_FM")"
  check
  [ "$(j .verdict)" = reject ]
  [[ "$(detail)" == *"root_test is declared more than once"* ]]
}

@test "test_defect accepts a tab after the colon and refuses near-misses of true" {
  defect_base
  write_plan "$(printf '%s\ntest_defect:\ttrue' "$GOOD_FM")"
  check
  [ "$(j .verdict)" = pass ]
  [ "$(j .test_defect)" = true ]
  for v in truet ttrue 'true t' tru; do
    write_plan "$(printf '%s\ntest_defect: %s' "$GOOD_FM" "$v")"
    check
    [ "$(j .verdict)" = reject ]
    [ "$(j .test_defect)" = false ]
  done
}

# --- decision 0120 (DR-049; 0116, DR-047): a path entry point, bats root tests

BATS_FM='slice: S03-gate
depends_on: []
root_test: tests/arb/gate.bats:the gate refuses: a missing file
entry_point: scripts/arb/lib/gate.sh
scope_paths: [scripts/arb/lib/gate.sh, tests/arb/gate.bats]
produces: []
consumes: []'
BATS_BODY='## Task 1: the gate
- [ ] write tests/arb/gate.bats:the gate refuses: a missing file
- [ ] make it pass'

@test "0120: a bats root test with a path entry point passes and is bound" {
  BODY="$BATS_BODY" write_plan "$BATS_FM"
  check
  [ "$(j .verdict)" = pass ]
  [ "$(j '.root_tests | tojson')" = '[{"dir":"tests/arb/gate.bats","name":"the gate refuses: a missing file","kind":"bats"}]' ]
  [ "$(j .entry_point)" = scripts/arb/lib/gate.sh ]
  [ "$(j .entry_kind)" = path ]
}

@test "0120: a Name entry point is still kind name" {
  write_plan "$GOOD_FM"
  check
  [ "$(j .entry_kind)" = name ]
}

@test "0120: a path entry point outside scope_paths rejects" {
  BODY="$BATS_BODY" write_plan "$(printf '%s\n' "$BATS_FM" | sed 's|^entry_point: .*|entry_point: scripts/arb/lib/other.sh|')"
  check
  [ "$(rules)" = 1 ]
  [[ "$(detail)" == *"entry_point path is outside scope_paths"* ]]
}

@test "0120: a malformed path entry point rejects" {
  for e in scripts/../x.sh /abs/x.sh scripts//x.sh scripts/lib/ './scripts/x.sh' 'scripts/a b.sh'; do
    BODY="$BATS_BODY" write_plan "$(printf '%s\n' "$BATS_FM" | sed "s|^entry_point: .*|entry_point: $e|;s|^scope_paths: .*|scope_paths: [scripts/, tests/arb/gate.bats]|")"
    check
    [ "$(j .verdict)" = reject ]
    [[ "$(detail)" == *"entry_point is not a clean relative path"* ]] || [[ "$(detail)" == *"more than one entry_point"* ]]
  done
}

@test "0120: a bats root test needs a path entry point" {
  BODY="$BATS_BODY" write_plan "$(printf '%s\n' "$BATS_FM" | sed 's|^entry_point: .*|entry_point: Existing|')"
  check
  [ "$(rules)" = 1 ]
  [[ "$(detail)" == *"a bats root test needs a path entry_point"* ]]
}

@test "0120: a bats root test outside scope_paths rejects" {
  BODY="$BATS_BODY" write_plan "$(printf '%s\n' "$BATS_FM" | sed 's|^scope_paths: .*|scope_paths: [scripts/arb/lib/gate.sh]|')"
  check
  [ "$(rules)" = 1 ]
  [[ "$(detail)" == *"root_test package is outside scope_paths"* ]]
}

@test "0120: a bats root test the scripts gate does not run rejects" {
  for f in tests/install/gate.bats tests/arb/sub/gate.bats samples/x/gate.bats scripts/gate.bats; do
    BODY="$(printf '%s\n' "$BATS_BODY" | sed "s|tests/arb/gate.bats|$f|")" write_plan "$(printf '%s\n' "$BATS_FM" | sed "s|tests/arb/gate.bats|$f|g;s|^scope_paths: .*|scope_paths: [scripts/, tests/, samples/]|")"
    check
    [ "$(j .verdict)" = reject ]
    [[ "$(detail)" == *"root_test must be"* ]]
  done
}

@test "0120: a sample's _test.bats suite is a bats root test" {
  BODY="$(printf '%s\n' "$BATS_BODY" | sed 's|tests/arb/gate.bats|samples/x/gate_test.bats|')" write_plan "$(printf '%s\n' "$BATS_FM" | sed 's|tests/arb/gate.bats|samples/x/gate_test.bats|g')"
  check
  [ "$(j .verdict)" = pass ]
  [ "$(j '.root_tests[0].dir')" = samples/x/gate_test.bats ]
}

@test "0120: a bats root test with an empty name rejects" {
  BODY='## Task 1: the gate
- [ ] write tests/arb/gate.bats:
- [ ] make it pass' write_plan "$(printf '%s\n' "$BATS_FM" | sed 's|^root_test: .*|root_test: "tests/arb/gate.bats:"|')"
  check
  [ "$(j .verdict)" = reject ]
  [[ "$(detail)" == *"root_test must be"* ]]
}

# 0203 replaces the blanket rejection: a Bats test_defect root binds to the
# suite at the base, and this base has none.
@test "0120: a test_defect plan cannot name a bats root test" {
  BODY="$BATS_BODY" write_plan "$BATS_FM
test_defect: true"
  check
  [ "$(j .verdict)" = reject ]
  [[ "$(detail)" == *"$NOT_BOUND"* ]]
}

@test "0120: a Go root in a directory named *.bats records no kind (a Go root)" {
  BODY='## Task 1: x
- [ ] write domain/thing.bats:TestRoot
- [ ] make it pass' write_plan "$(printf '%s\n' "$GOOD_FM" | sed 's|^root_test: .*|root_test: domain/thing.bats:TestRoot|;s|^scope_paths: .*|scope_paths: [domain/, adapter/runner/, cmd/arbitron/]|')"
  check
  [ "$(j '.root_tests | tojson')" = '[{"dir":"domain/thing.bats","name":"TestRoot"}]' ]
}

@test "0120: a directory-only scope does not cover a bats suite file" {
  BODY="$BATS_BODY" write_plan "$(printf '%s\n' "$BATS_FM" | sed 's|^scope_paths: .*|scope_paths: [scripts/arb/lib/gate.sh, tests/arb/gate.bats/]|')"
  check
  [ "$(rules)" = 1 ]
  [[ "$(detail)" == *"root_test package is outside scope_paths"* ]]
}

@test "0120: a step naming a longer bats test title does not name the root" {
  BODY='## Task 1: the gate
- [ ] write tests/arb/gate.bats:the gate refuses: a missing file incorrectly
- [ ] make it pass' write_plan "$BATS_FM"
  check
  [ "$(rules)" = 1 ]
  [[ "$(detail)" == *"root_test is not named in any task step"* ]]
  BODY='## Task 1: the gate
- [ ] write `tests/arb/gate.bats:the gate refuses: a missing file` first
- [ ] make it pass' write_plan "$BATS_FM"
  check
  [ "$(j .verdict)" = pass ]
  BODY="## Task 1: the gate
- [ ] write tests/arb/gate.bats:the gate refuses: a missing file's other case
- [ ] make it pass" write_plan "$BATS_FM"
  check
  [ "$(rules)" = 1 ]
}

@test "0120: a bats root title must be plain: no quote, backslash, dollar, backtick or edge blank" {
  for t in 'the \147ate' 'say \"hi\"' 'cost $x' 'it`s' "it's" 'trailing ' "$(printf 'caf\303\251')"; do
    BODY="## Task 1: the gate
- [ ] write \`tests/arb/gate.bats:$t\`
- [ ] make it pass" write_plan "$(printf '%s\n' "$BATS_FM" | T="$t" awk '/^root_test:/ { print "root_test: \"tests/arb/gate.bats:" ENVIRON["T"] "\""; next } 1')"
    check
    [ "$(j .verdict)" = reject ]
    [[ "$(detail)" == *"root_test must be"* ]]
  done
}

@test "0120: a Go root test with a path entry point rejects" {
  BODY='## Task 1: the job
- [ ] write cmd/arbitron:TestLayoutBuild_Hosted reading .github/workflows/layout.yml
- [ ] change it' write_plan 'slice: S04-ci
depends_on: []
root_test: cmd/arbitron:TestLayoutBuild_Hosted
entry_point: .github/workflows/layout.yml
scope_paths: [.github/workflows/layout.yml, cmd/arbitron/]
produces: []
consumes: []'
  check
  [ "$(rules)" = 1 ]
  [[ "$(detail)" == *"a path entry_point needs bats root tests only"* ]]
}

# --- race (decision 0172)

# recorded <filter>: the filter read from the record stdout's plan_sha256 names.
recorded() { jq -r "$1" "$(PLANREC)/$(j .plan_sha256).json"; }

@test "race literals are recorded as booleans" {
  defect_base
  for c in 'race: true|true' 'race: false|false' "$(printf 'race:\ttrue|true')"; do
    write_plan "$DEFECT_FM
${c%|*}"
    check
    [ "$status" -eq 0 ]
    [ "$(j .verdict)" = pass ]
    [ "$(j '.race | type')" = boolean ]
    [ "$(j .race)" = "${c##*|}" ]
    [ "$(recorded '.race | type')" = boolean ]
    [ "$(recorded .race)" = "${c##*|}" ]
    [ "$(j .test_file)" = adapter/runner/r_test.go ]
    [ "$(recorded .test_file)" = adapter/runner/r_test.go ]
  done
}

@test "race defaults to false when absent from front matter" {
  defect_base
  for fm in "$GOOD_FM" "$DEFECT_FM"; do
    write_plan "$fm"
    [ "$fm" != "$DEFECT_FM" ] || printf '\nrace: true\n' >> "$T/plan.md"
    check
    [ "$status" -eq 0 ]
    [ "$(j .verdict)" = pass ]
    [ "$(j '.race | type')" = boolean ]
    [ "$(j .race)" = false ]
    [ "$(recorded '.race | type')" = boolean ]
    [ "$(recorded .race)" = false ]
  done
}

@test "race rejects values other than one bare boolean" {
  defect_base
  for v in 'race: yes' 'race: TRUE' 'race: 0' 'race: null' 'race: "true"' "race: 'false'" 'race: [true]' 'race:' 'race:
  - true' 'race: truet' 'race: false false' 'race: true
race: true' 'race: false
race: false' 'race: true
race: false'; do
    write_plan "$DEFECT_FM
$v"
    check
    [ "$status" -eq 0 ]
    [ "$(j .verdict)" = reject ]
    [ "$(rules)" = 1 ]
    [[ "$(detail)" == *"race must be a bare boolean"* ]]
    [ "$(recorded .verdict)" = reject ]
  done
}

@test "race requires a valid test defect declaration" {
  defect_base
  for fm in "$GOOD_FM" "$GOOD_FM
test_defect: \"true\""; do
    for v in true false; do
      write_plan "$fm
race: $v"
      check
      [ "$status" -eq 0 ]
      [ "$(j .verdict)" = reject ]
      [ "$(rules)" = 1 ]
      [[ "$(detail)" == *"race requires a valid test_defect: true"* ]]
    done
  done
}

@test "race rejects near-miss spellings of the declaration" {
  defect_base
  for v in 'race : true' 'race:true' 'race: true # why' "$(printf 'race: true\r')"; do
    write_plan "$DEFECT_FM
$v"
    check
    [ "$status" -eq 0 ]
    [ "$(j .verdict)" = reject ]
    [ "$(rules)" = 1 ]
    [[ "$(detail)" == *"race must be a bare boolean"* ]]
    [ "$(j .race)" = false ]
    [ "$(recorded .race)" = false ]
  done
}

@test "race is read only from a top-level key of that exact name" {
  defect_base
  for v in '  race: true' 'Race: true' 'racer: true' '# race: true'; do
    write_plan "$DEFECT_FM
$v"
    check
    [ "$status" -eq 0 ]
    [ "$(j .verdict)" = pass ]
    [ "$(j '.race | type')" = boolean ]
    [ "$(j .race)" = false ]
    [ "$(recorded .race)" = false ]
  done
}

# --- decision 0203: Bats test-defect roots

BATS_TITLE='the gate refuses: a missing file'
BATS_TD_FM="$BATS_FM
test_defect: true"
NOT_BOUND='test_defect bats root_test must be declared exactly once in a regular file at the base'

# decl <title> [<lead>] [<gap>]: one plain Bats block running the entry
# script. Built with printf: a line starting "@test" here would be a test.
decl() { printf '%s@test%s"%s" {\n  run sh scripts/arb/lib/gate.sh\n}\n' "${2:-}" "${3:- }" "$1"; }

# commit_base: commit the work tree and make it the base.
commit_base() {
  git -C "$W" add -A
  git -C "$W" commit -q --allow-empty -m bats-base
  BASE="$(git -C "$W" rev-parse HEAD)"
}

# bats_base [<suite text>]: a base holding the entry script and the suite.
bats_base() {
  mkdir -p "$W/scripts/arb/lib" "$W/tests/arb"
  printf '#!/bin/sh\nexit 0\n' > "$W/scripts/arb/lib/gate.sh"
  rm -rf "$W/tests/arb/gate.bats"
  if [ $# -gt 0 ]; then printf '%s\n' "$1" > "$W/tests/arb/gate.bats"
  else decl "$BATS_TITLE" > "$W/tests/arb/gate.bats"; fi
  commit_base
}

bats_check() { BODY="${2:-$BATS_BODY}" write_plan "${1:-$BATS_TD_FM}"; check; }

assert_bound() {
  local rec want
  want='[{"dir":"tests/arb/gate.bats","name":"the gate refuses: a missing file","kind":"bats"}]'
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = pass ]
  [ "$(j .test_defect)" = true ]
  [ "$(j .test_file)" = tests/arb/gate.bats ]
  [ "$(j '.root_tests | tojson')" = "$want" ]
  [ "$(j .entry_kind)" = path ]
  [ "$(j '.race | tojson')" = false ]
  rec="$(PLANREC)/$(j .plan_sha256).json"
  [ "$(jq -r .test_defect "$rec")" = true ]
  [ "$(jq -r .test_file "$rec")" = tests/arb/gate.bats ]
  [ "$(jq -c .root_tests "$rec")" = "$want" ]
  [ "$(jq -r .entry_kind "$rec")" = path ]
  [ "$(jq -c .race "$rec")" = false ]
}

# rejects <substring of a violation>: the last check rejected with it, rule 1.
rejects() {
  [ "$(j .verdict)" = reject ]
  [ "$(rules)" = 1 ]
  [[ "$(detail)" == *"$1"* ]]
}

@test "bats defect binds the base suite" {
  bats_base
  decl 'renamed at head' > "$W/tests/arb/gate.bats"
  git -C "$W" commit -q -am head-change
  printf 'dirty\n' > "$W/tests/arb/gate.bats"
  bats_check
  assert_bound
  # and with no Go module at the base
  git -C "$W" checkout -q -- tests/arb/gate.bats
  git -C "$W" rm -q go.mod
  bats_base
  bats_check
  assert_bound
}

@test "bats defect binds a declaration with complex body" {
  bats_base "$(printf '@test "%s" {\n  python3 - <<PY\nlog = open("x", "w")\nlog.flush()\nPY\n  run sh scripts/arb/lib/gate.sh\n}\n' "$BATS_TITLE")"
  bats_check
  assert_bound
  bats_base "$(decl "$BATS_TITLE"; decl "$BATS_TITLE and more")"
  bats_check
  assert_bound
}

@test "bats defect rejects missing and duplicate base tests" {
  # no suite at the base
  bats_base
  rm "$W/tests/arb/gate.bats"; commit_base
  bats_check; rejects "$NOT_BOUND"
  # a directory in its place
  mkdir -p "$W/tests/arb/gate.bats"
  decl "$BATS_TITLE" > "$W/tests/arb/gate.bats/inner"; commit_base
  bats_check; rejects "$NOT_BOUND"
  # a symlink whose blob is a valid declaration
  bats_base
  h="$(decl "$BATS_TITLE" | git -C "$W" hash-object -w --stdin)"
  git -C "$W" update-index --cacheinfo "120000,$h,tests/arb/gate.bats"
  git -C "$W" commit -q -m symlink; BASE="$(git -C "$W" rev-parse HEAD)"
  [ "$(git -C "$W" ls-tree "$BASE" tests/arb/gate.bats | cut -c1-6)" = 120000 ]
  bats_check; rejects "$NOT_BOUND"
  # no exact title: a comment, a longer title, a prefix of the line
  for text in "$(decl "$BATS_TITLE" '# ')" "$(decl "$BATS_TITLE and more")" \
    "$(decl "a $BATS_TITLE")" "$(decl other)"; do
    bats_base "$text"
    bats_check; rejects "$NOT_BOUND"
  done
  # the exact declaration only at HEAD
  bats_base "$(decl other)"
  decl "$BATS_TITLE" > "$W/tests/arb/gate.bats"
  git -C "$W" commit -q -am head-only
  bats_check; rejects "$NOT_BOUND"
  # two declarations, however the second is spaced or quoted
  for text in "$(decl "$BATS_TITLE"; decl "$BATS_TITLE")" \
    "$(decl "$BATS_TITLE"; decl "$BATS_TITLE" '  ' '   ')" \
    "$(decl "$BATS_TITLE"; decl "$BATS_TITLE" '' "$(printf '\t')")" \
    "$(decl "$BATS_TITLE"; printf "@test '%s'  { true; }\n" "$BATS_TITLE")"; do
    bats_base "$text"
    bats_check; rejects "$NOT_BOUND"
  done
}

@test "bats defect rejects race and multiple roots" {
  bats_base
  bats_check; assert_bound
  for v in true false; do
    bats_check "$BATS_TD_FM
race: $v"
    rejects "race is a Go-only declaration"
  done
  for second in "tests/arb/gate.bats:other" "adapter/runner:TestDispatch_Root"; do
    bats_check "$(printf '%s\n' "$BATS_TD_FM" | sed "s|^root_test: .*|root_test: [tests/arb/gate.bats:$BATS_TITLE, $second]|;s|^scope_paths: .*|scope_paths: [scripts/arb/lib/gate.sh, tests/arb/gate.bats, adapter/runner/]|;s|^entry_point: .*|entry_point: scripts/arb/lib/gate.sh|")" \
      "$BATS_BODY
- [ ] also $second"
    [ "$(j .verdict)" = reject ]
    [[ "$(detail)" == *"test_defect plans name exactly one root_test"* ]]
  done
}

@test "bats defect retains path and scope rules" {
  bats_base
  bats_check; assert_bound
  bats_check "$(printf '%s\n' "$BATS_TD_FM" | sed 's|^entry_point: .*|entry_point: Existing|')"
  rejects "a bats root test needs a path entry_point"
  bats_check "$(printf '%s\n' "$BATS_TD_FM" | sed 's|^scope_paths: .*|scope_paths: [tests/arb/gate.bats]|')"
  rejects "entry_point path is outside scope_paths"
  bats_check "$(printf '%s\n' "$BATS_TD_FM" | sed 's|^scope_paths: .*|scope_paths: [scripts/arb/lib/gate.sh]|')"
  rejects "root_test package is outside scope_paths"
  bats_check "$BATS_TD_FM" '## Task 1: the gate
- [ ] make it pass'
  rejects "root_test is not named in any task step"
  # a sample suite stays for ordinary Bats slices only
  mkdir -p "$W/samples/x"
  decl "$BATS_TITLE" > "$W/samples/x/gate_test.bats"; commit_base
  bats_check "$(printf '%s\n' "$BATS_TD_FM" | sed 's|tests/arb/gate.bats|samples/x/gate_test.bats|g')" \
    "$(printf '%s\n' "$BATS_BODY" | sed 's|tests/arb/gate.bats|samples/x/gate_test.bats|')"
  rejects "test_defect bats root_test must be in tests/arb/"
}

@test "bats defect binds an executable suite" {
  bats_base
  git -C "$W" update-index --chmod=+x tests/arb/gate.bats
  git -C "$W" commit -q -m exec; BASE="$(git -C "$W" rev-parse HEAD)"
  [ "$(git -C "$W" ls-tree "$BASE" tests/arb/gate.bats | cut -c1-6)" = 100755 ]
  bats_check
  assert_bound
}

@test "bats defect records nothing when the base suite cannot be read" {
  bats_base
  local real; real="$(command -v git)"
  local PATH="$T/stubs:$PATH"
  stub git 'for a in "$@"; do [ "$a" = blob ] && { echo "fatal: simulated" >&2; exit 128; }; done; exec '"$real"' "$@"'
  bats_check
  [ "$status" -eq 1 ]
  [ -z "$output" ]
  [[ "$stderr" == *"cannot read tests/arb/gate.bats"* ]]
  [ -z "$(ls "$(PLANREC)" 2>/dev/null)" ]
}

@test "bats defect records nothing when the base suite cannot be listed" {
  bats_base
  local real; real="$(command -v git)"
  local PATH="$T/stubs:$PATH"
  stub git 'case " $* " in *" ls-tree -r "*) ;; *" ls-tree "*) echo "fatal: simulated" >&2; exit 128 ;; esac; exec '"$real"' "$@"'
  bats_check
  [ "$status" -eq 1 ]
  [ -z "$output" ]
  [[ "$stderr" == *"cannot read tests/arb/gate.bats"* ]]
  [ -z "$(ls "$(PLANREC)" 2>/dev/null)" ]
}

@test "bats defect binds one declaration among comments and spacing variants" {
  bats_base "$(printf '# %s "%s" {\n\t%s    "%s"   {\n  run sh scripts/arb/lib/gate.sh\n}\n' \
    '@test' "$BATS_TITLE" '@test' "$BATS_TITLE")"
  bats_check
  assert_bound
}
