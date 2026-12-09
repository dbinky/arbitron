#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers

# A bare origin and a work clone at $WS/work on arb/fix-x, cut from BASE. The
# approved plan's root test is pkg/a:TestBug. ev() writes a gates.sh summary
# for a commit under the trusted root, as gates.sh would.
setup() {
  arb_setup
  isolate_path
  mkrepo "$T/seed"
  commit_file "$T/seed" pkg/a/a.go 'package a'
  git clone -q --bare "$T/seed" "$T/origin.git"
  WS="$T/ws"; WORK="$WS/work"
  mkdir -p "$WS"
  git clone -q "$T/origin.git" "$WORK"
  BASE="$(git -C "$WORK" rev-parse HEAD)"
  git -C "$WORK" checkout -q -b arb/fix-x
  export ARB_TRUSTED_ROOT="$T/trusted"
  printf -- '---\nslice: FIX-1\n---\n' > "$T/plan.md"
  PSHA="$(approve_plan "$T/plan.md" "$BASE" '{"root_tests":[{"dir":"pkg/a","name":"TestBug"}]}')"
}

head_sha() { git -C "$WORK" rev-parse HEAD; }

ROOTSRC='package a

import "testing"

func TestBug(t *testing.T) {}'

# ev [jq-filter]: a summary for HEAD: build pass, go-tests fail, TestBug new.
ev() {
  local h; h="$(head_sha)"
  mkdir -p "$T/trusted/evidence/run-0001/$h"
  jq -n --arg h "$h" --arg b "$BASE" '
    {verdict:"fail", partial:true, base_sha:$b, head_sha:$h, run_id:"run-0001", runner:"container",
     gates:{build:{status:"pass"}, "go-tests":{status:"fail"}},
     new_failures:["example.com/m/pkg/a TestBug"]}' | jq "${1:-.}" > "$T/trusted/evidence/run-0001/$h/summary.json"
}

snap() {
  jq -nc --arg w "$WORK" --arg ws "$WS" --arg b "$BASE" --arg u "file://$T/origin.git" --arg p "$PSHA" '
    {init: {work_dir:$w, workspace:$ws, base_sha:$b, target:"main", branch:"arb/fix-x", run_id:"run-0001", repo_url:$u},
     slice: {plan_sha256:$p}}'
}

red() { run_lib repro-check.sh "$(snap | jq -c "${1:-.}")" --init-key init --slice-key slice red; }
kept() { run_lib repro-check.sh "$(snap | jq -c "${1:-.}")" --init-key init --slice-key slice --red-key repro kept; }

# red_commit: the reproducing test, committed, judged red.
red_commit() {
  commit_file "$WORK" pkg/a/a_test.go "$ROOTSRC"
  ev
  red
  [ "$(j .verdict)" = red ]
  RED="$(head_sha)"
}

with_red() { printf '.repro = {red_sha: "%s", verdict: "red"}' "${1:-$RED}"; }

# --- red: happy path

@test "red: a test-only commit whose root test is a new failure, build passing" {
  commit_file "$WORK" pkg/a/a_test.go "$ROOTSRC"
  ev
  red
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = red ]
  [ "$(j .red_sha)" = "$(head_sha)" ]
  [ "$(j '.root_tests | join(",")')" = "example.com/m/pkg/a TestBug" ]
  [ "$(j '.files | join(",")')" = "pkg/a/a_test.go" ]
  [ "$(j '.reasons | length')" = 0 ]
  jq -e --arg h "$(head_sha)" '.verdict == "red" and .red_sha == $h' "$T/trusted/evidence/run-0001/repro/$(head_sha).json"
}

@test "red: testdata files count as test files" {
  commit_file "$WORK" pkg/a/testdata/case.json '{}'
  commit_file "$WORK" pkg/a/a_test.go "$ROOTSRC"
  ev
  red
  [ "$(j .verdict)" = red ]
}

@test "red: a root test in the module's root directory" {
  PSHA="$(approve_plan "$T/plan.md" "$BASE" '{"root_tests":[{"dir":".","name":"TestTop"}]}')"
  commit_file "$WORK" top_test.go 'package m

func TestTop(t *testing.T) {}'
  ev '.new_failures = ["example.com/m TestTop"]'
  red
  [ "$(j .verdict)" = red ]
}

# --- red: not red

@test "not red: the root test is not among the new failures" {
  commit_file "$WORK" pkg/a/a_test.go 'package a'
  ev '.new_failures = ["example.com/m/pkg/a TestOther"]'
  red
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = not_red ]
  [[ "$(j '.reasons | join(" ")')" == *root_test_not_failing* ]]
  [ ! -e "$T/trusted/evidence/run-0001/repro/$(head_sha).json" ]
}

@test "not red: a build failure (a test that does not compile) is not a reproduction" {
  commit_file "$WORK" pkg/a/a_test.go 'package a'
  ev '.gates.build.status = "fail"'
  red
  [ "$(j .verdict)" = not_red ]
  [[ "$(j '.reasons | join(" ")')" == *build_not_passing* ]]
}

@test "not red: go-tests skipped or passing" {
  commit_file "$WORK" pkg/a/a_test.go 'package a'
  ev '.gates["go-tests"].status = "pass"'
  red
  [ "$(j .verdict)" = not_red ]
  [[ "$(j '.reasons | join(" ")')" == *go_tests_not_failing* ]]
}

@test "not red: the commit changes a non-test file" {
  commit_file "$WORK" pkg/a/a_test.go 'package a'
  commit_file "$WORK" pkg/a/a.go 'package a // fixed already'
  ev
  red
  [ "$(j .verdict)" = not_red ]
  [[ "$(j '.reasons | join(" ")')" == *non_test_change* ]]
  [[ "$(j '.non_test_files | join(",")')" == pkg/a/a.go ]]
}

@test "not red: nothing changed since the base" {
  ev '.new_failures = []'
  red
  [ "$(j .verdict)" = not_red ]
  [[ "$(j '.reasons | join(" ")')" == *no_change* ]]
}

@test "not red: every root test must fail, not just one" {
  PSHA="$(approve_plan "$T/plan.md" "$BASE" '{"root_tests":[{"dir":"pkg/a","name":"TestBug"},{"dir":"pkg/a","name":"TestBug2"}]}')"
  commit_file "$WORK" pkg/a/a_test.go "$ROOTSRC
func TestBug2(t *testing.T) {}"
  ev
  red
  [ "$(j .verdict)" = not_red ]
}

# --- red: refused (exit 3, no record)

@test "refused: no gate evidence for HEAD" {
  commit_file "$WORK" pkg/a/a_test.go 'package a'
  red
  [ "$status" -eq 3 ]
  [ -z "$output" ]
}

@test "refused: evidence for another base, sha or runner" {
  commit_file "$WORK" pkg/a/a_test.go 'package a'
  for f in '.base_sha = "0000000000000000000000000000000000000000"' '.head_sha = "1111111111111111111111111111111111111111"' '.runner = "host"' '.run_id = "run-0002"'; do
    ev "$f"
    red
    [ "$status" -eq 3 ]
  done
}

@test "refused: a slice naming no approved plan" {
  commit_file "$WORK" pkg/a/a_test.go 'package a'
  ev
  red '.slice.plan_sha256 = "'"$(printf '%064d' 0)"'"'
  [ "$status" -eq 3 ]
  red 'del(.slice)'
  [ "$status" -eq 3 ]
}

@test "refused: uncommitted changes in the work tree" {
  commit_file "$WORK" pkg/a/a_test.go 'package a'
  ev
  echo dirty >> "$WORK/pkg/a/a.go"
  red
  [ "$status" -eq 3 ]
}

@test "a verdict or red_sha on stdin is ignored" {
  commit_file "$WORK" pkg/a/a_test.go 'package a'
  ev '.new_failures = []'
  red '.verdict = "red" | .red_sha = "x" | .new_failures = ["example.com/m/pkg/a TestBug"]'
  [ "$(j .verdict)" = not_red ]
}

# --- kept

@test "kept: the fix changes only code; the reproducing files are as they were" {
  red_commit
  commit_file "$WORK" pkg/a/a.go 'package a // fixed'
  kept "$(with_red)"
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = kept ]
  [ "$(j .red_sha)" = "$RED" ]
  [ "$(j .head_sha)" = "$(head_sha)" ]
}

@test "not kept: the fix edits the reproducing test" {
  red_commit
  commit_file "$WORK" pkg/a/a_test.go 'package a // weakened'
  commit_file "$WORK" pkg/a/a.go 'package a // fixed'
  kept "$(with_red)"
  [ "$(j .verdict)" = not_kept ]
  [[ "$(j '.touched | join(",")')" == pkg/a/a_test.go ]]
}

@test "not kept: the fix deletes the reproducing test" {
  red_commit
  git -C "$WORK" rm -q pkg/a/a_test.go && git -C "$WORK" commit -q -m gone
  kept "$(with_red)"
  [ "$(j .verdict)" = not_kept ]
}

@test "not kept: the head does not descend from the red commit" {
  red_commit
  git -C "$WORK" reset -q --hard "$BASE"
  commit_file "$WORK" pkg/a/a.go 'package a // fixed'
  kept "$(with_red)"
  [ "$(j .verdict)" = not_kept ]
  [[ "$(j '.reasons | join(" ")')" == *not_descended* ]]
}

@test "refused: kept needs this run's red record for the named sha" {
  red_commit
  commit_file "$WORK" pkg/a/a.go 'package a // fixed'
  kept "$(with_red "$BASE")"
  [ "$status" -eq 3 ]
  kept 'del(.repro)'
  [ "$status" -eq 3 ]
  jq '.verdict = "not_red"' "$T/trusted/evidence/run-0001/repro/$RED.json" > "$T/r" && mv "$T/r" "$T/trusted/evidence/run-0001/repro/$RED.json"
  kept "$(with_red)"
  [ "$status" -eq 3 ]
}

# --- bad input (exit 2)

@test "bad input: unknown mode, missing keys, no init output" {
  run_lib repro-check.sh "$(snap)" --init-key init --slice-key slice sideways
  [ "$status" -eq 2 ]
  run_lib repro-check.sh "$(snap)" --slice-key slice red
  [ "$status" -eq 2 ]
  run_lib repro-check.sh "$(snap)" --init-key init --slice-key slice kept
  [ "$status" -eq 2 ]
  run_lib repro-check.sh '{}' --init-key init --slice-key slice red
  [ "$status" -eq 2 ]
}

# --- PR #32 review round 1

@test "not red: a root test that is not defined in a _test.go file of its package (a forged event)" {
  commit_file "$WORK" pkg/a/a_test.go 'package a // mentions TestBug but defines nothing'
  ev
  red
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = not_red ]
  [[ "$(j '.reasons | join(" ")')" == *root_test_not_defined* ]]
}

@test "not red: a root test defined only in another package does not count" {
  commit_file "$WORK" pkg/b/b_test.go "$(printf '%s' "$ROOTSRC" | sed 's/package a/package b/')"
  commit_file "$WORK" pkg/a/a_test.go 'package a'
  ev
  red
  [ "$(j .verdict)" = not_red ]
}

@test "refused: build or go-tests skipped or absent in the evidence" {
  commit_file "$WORK" pkg/a/a_test.go "$ROOTSRC"
  for f in '.gates.build = {status:"skipped", reason:"not_selected"}' '.gates["go-tests"] = {status:"skipped", reason:"not_selected"}' 'del(.gates.build)' 'del(.gates["go-tests"])'; do
    ev "$f"
    red
    [ "$status" -eq 3 ]
  done
}

@test "not kept: the fix changes any test file, even one the red commit did not touch" {
  commit_file "$WORK" pkg/a/helper_test.go 'package a // helper'
  red_commit
  commit_file "$WORK" pkg/a/helper_test.go 'package a // helper weakened'
  commit_file "$WORK" pkg/a/a.go 'package a // fixed'
  kept "$(with_red)"
  [ "$(j .verdict)" = not_kept ]
  [[ "$(j '.touched | join(",")')" == pkg/a/helper_test.go ]]
}

@test "not kept: the fix changes a testdata file" {
  red_commit
  commit_file "$WORK" pkg/a/testdata/golden.txt 'new golden'
  kept "$(with_red)"
  [ "$(j .verdict)" = not_kept ]
}

# --- PR #32 review round 3

# failing_git <subcommand>: git fails that subcommand; everything else is real.
failing_git() {
  local real; real="$(readlink -f "$T/bin/git")"
  stub git 'for a in "$@"; do [ "$a" = '"$1"' ] && { echo "fatal: simulated" >&2; exit 128; }; done; exec '"$real"' "$@"'
}

@test "refused: a work tree that cannot be inspected is not treated as clean" {
  commit_file "$WORK" pkg/a/a_test.go "$ROOTSRC"
  ev
  failing_git diff-files
  red
  [ "$status" -eq 3 ]
  [ -z "$output" ]
  [[ "$stderr" == *"cannot inspect"* ]]
}

@test "refused: a fatal index refresh is not treated as a clean work tree" {
  commit_file "$WORK" pkg/a/a_test.go "$ROOTSRC"
  ev
  local real; real="$(readlink -f "$T/bin/git")"
  stub git 'for a in "$@"; do [ "$a" = --refresh ] && { echo "fatal: simulated" >&2; exit 128; }; done; exec '"$real"' "$@"'
  red
  [ "$status" -eq 3 ]
  [[ "$stderr" == *"cannot inspect"* ]]
}

# --- Vitest roots (decision 0032): a dashboard test file as the root test

VROOT='{"root_tests":[{"dir":"dashboard/src/routes","name":"Queue.test.tsx"}],"scope_paths":["dashboard/src/","adapter/dashboard/dist/"]}'
VSRC="import { it, expect } from 'vitest'
it('reaches the 101st task', () => { expect(1).toBe(2) })"

# vev [jq-filter]: a summary for HEAD: the dashboard gate failed with tsc
# passing and the root file failing; the Go gates skipped.
vev() {
  local h; h="$(head_sha)"
  mkdir -p "$T/trusted/evidence/run-0001/$h"
  jq -n --arg h "$h" --arg b "$BASE" --arg p "${PSHA:-}" '
    {verdict:"fail", partial:true, base_sha:$b, head_sha:$h, run_id:"run-0001", runner:"container",
     plan_sha256:(if $p == "" then null else $p end),
     gates:{build:{status:"skipped"}, "go-tests":{status:"skipped"}, dashboard:{status:"fail"}},
     new_failures:[],
     dashboard_tests:{tsc:"pass", vitest:"fail", report:"present",
                      files:{"dashboard/src/routes/Queue.test.tsx":"fail"},
                      cases:{"dashboard/src/routes/Queue.test.tsx":{"reaches the 101st task":"failed"}}}}' |
    jq "${1:-.}" | jq '.dashboard_tests.typed //= ((.dashboard_tests.files // {}) | keys) | .dashboard_tests.flags //= {}
                       | if .dashboard_tests | has("inputs") then . else .dashboard_tests.inputs = [] end
                       | if .dashboard_tests | has("alone") then . else .dashboard_tests.alone = ((.dashboard_tests.files // {}) | if type == "object" then with_entries(.value = {loaded: [.key], inputs: [], outside: []}) else {} end) end
                       | if .dashboard_tests | has("base") then . else .dashboard_tests.base = ((.dashboard_tests.files // {}) | map_values({})) end
                       # The run of each root alone saw what the full suite saw,
                       # unless a test says otherwise.
                       | (.dashboard_tests.cases // {}) as $c
                       | .dashboard_tests.alone |= (if type == "object" then with_entries(if (.value | type) == "object" and (.value | has("cases") | not)
                                                      then .value.cases = ($c[.key] // {}) else . end) else . end)' > "$T/trusted/evidence/run-0001/$h/summary.json"
}

# vgreen [jq-filter]: the full gates' summary for HEAD after a fix: the root
# file and its red case passed.
vgreen() {
  vev '.verdict = "pass" | .gates.dashboard.status = "pass" | .dashboard_tests.vitest = "pass"
       | .dashboard_tests.files["dashboard/src/routes/Queue.test.tsx"] = "pass"
       | .dashboard_tests.cases["dashboard/src/routes/Queue.test.tsx"]["reaches the 101st task"] = "passed"'
  [ -z "${1:-}" ] || { local f="$T/trusted/evidence/run-0001/$(head_sha)/summary.json"; jq "$1" "$f" > "$f.n" && mv "$f.n" "$f"; }
}

vplan() { PSHA="$(approve_plan "$T/plan.md" "$BASE" "${1:-$VROOT}")"; }

@test "vitest red: a dashboard test-only commit whose root file fails, tsc passing" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev
  red
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = red ]
  [ "$(j '.root_tests | join(",")')" = "dashboard/src/routes/Queue.test.tsx" ]
  [ "$(j '.reasons | length')" = 0 ]
  [ -f "$T/trusted/evidence/run-0001/repro/$(head_sha).json" ]
}

@test "vitest red: the Go gates are not required for a Vitest-only plan" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev 'del(.gates.build) | del(.gates["go-tests"])'
  red
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = red ]
}

@test "vitest not red: the root file passes" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev '.dashboard_tests.files["dashboard/src/routes/Queue.test.tsx"] = "pass"'
  red
  [ "$(j .verdict)" = not_red ]
  [[ "$(j '.reasons | join(" ")')" == *root_test_not_failing* ]]
}

@test "vitest not red: a file that errors without a failed assertion is not a reproduction" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev '.dashboard_tests.files["dashboard/src/routes/Queue.test.tsx"] = "error"'
  red
  [ "$(j .verdict)" = not_red ]
  [[ "$(j '.reasons | join(" ")')" == *root_test_not_failing* ]]
}

@test "vitest not red: the root file is absent from the results" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev '.dashboard_tests.files = {"dashboard/src/routes/Other.test.tsx":"fail"}'
  red
  [ "$(j .verdict)" = not_red ]
  [[ "$(j '.reasons | join(" ")')" == *root_test_not_failing* ]]
}

@test "vitest not red: tsc failing (a test that does not type-check reproduces nothing)" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev '.dashboard_tests.tsc = "fail"'
  red
  [ "$(j .verdict)" = not_red ]
  [[ "$(j '.reasons | join(" ")')" == *tsc_not_passing* ]]
}

@test "vitest not red: vitest passing" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev '.dashboard_tests.vitest = "pass"'
  red
  [ "$(j .verdict)" = not_red ]
  [[ "$(j '.reasons | join(" ")')" == *dashboard_not_failing* ]]
}

@test "vitest not red: a dashboard source change is not a test change" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.tsx 'export const q = 1'
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev
  red
  [ "$(j .verdict)" = not_red ]
  [ "$(j '.non_test_files | join(",")')" = "dashboard/src/routes/Queue.tsx" ]
}

@test "vitest not red: the test setup file is not a test file" {
  vplan
  commit_file "$WORK" dashboard/src/test-setup.ts 'export {}'
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev
  red
  [ "$(j .verdict)" = not_red ]
  [[ "$(j '.reasons | join(" ")')" == *non_test_change* ]]
}

@test "vitest not red: a *.test.ts outside dashboard/ is not a test file" {
  vplan
  commit_file "$WORK" scripts/x.test.ts 'export {}'
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev
  red
  [ "$(j .verdict)" = not_red ]
  [[ "$(j '.reasons | join(" ")')" == *non_test_change* ]]
}

@test "vitest not red: the root file does not exist at HEAD" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Other.test.tsx "$VSRC"
  vev
  red
  [ "$(j .verdict)" = not_red ]
  [[ "$(j '.reasons | join(" ")')" == *root_test_not_defined* ]]
}

@test "vitest red refused: the dashboard gate did not run" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev '.gates.dashboard.status = "skipped"'
  red
  [ "$status" -eq 3 ]
}

@test "vitest red refused: no dashboard test results in the evidence" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev 'del(.dashboard_tests)'
  red
  [ "$status" -eq 3 ]
}

@test "vitest red refused: a Go root still needs build and go-tests" {
  vplan '{"root_tests":[{"dir":"pkg/a","name":"TestBug"},{"dir":"dashboard/src/routes","name":"Queue.test.tsx"}],"scope_paths":["dashboard/src/","pkg/"]}'
  commit_file "$WORK" pkg/a/a_test.go "$ROOTSRC"
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev
  red
  [ "$status" -eq 3 ]
}

@test "mixed red: both a Go root and a Vitest root must fail" {
  vplan '{"root_tests":[{"dir":"pkg/a","name":"TestBug"},{"dir":"dashboard/src/routes","name":"Queue.test.tsx"}],"scope_paths":["dashboard/src/","pkg/"]}'
  commit_file "$WORK" pkg/a/a_test.go "$ROOTSRC"
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev '.gates.build.status = "pass" | .gates["go-tests"].status = "fail" | .new_failures = ["example.com/m/pkg/a TestBug"]'
  red
  [ "$(j .verdict)" = red ]
  vev '.gates.build.status = "pass" | .gates["go-tests"].status = "fail" | .new_failures = []'
  red
  [ "$(j .verdict)" = not_red ]
  vev '.gates.build.status = "pass" | .gates["go-tests"].status = "fail" | .new_failures = ["example.com/m/pkg/a TestBug"] | .dashboard_tests.files = {}'
  red
  [ "$(j .verdict)" = not_red ]
}

@test "vitest kept: a dashboard test file changed after red is not kept" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev
  red
  [ "$(j .verdict)" = red ]
  RED="$(head_sha)"
  commit_file "$WORK" dashboard/src/routes/Queue.tsx 'export const q = 2'
  commit_file "$WORK" dashboard/src/graph/G.test.ts 'export {}'
  vgreen
  kept "$(with_red)"
  [ "$(j .verdict)" = not_kept ]
  [ "$(j '.touched | join(",")')" = "dashboard/src/graph/G.test.ts" ]
}

@test "vitest kept: HEAD evidence taken without the slice key, for another plan, or without a root's alone record is no evidence" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev; red; [ "$(j .verdict)" = red ] || { echo "$output" >&3; false; }
  RED="$(head_sha)"
  commit_file "$WORK" dashboard/src/routes/Queue.tsx 'export const q = 2'
  vgreen
  kept "$(with_red)"
  [ "$(j .verdict)" = kept ] || { echo "$output" >&3; false; }
  for f in '.plan_sha256 = null' '.plan_sha256 = "0000000000000000000000000000000000000000000000000000000000000000"'; do
    vgreen "$f"
    kept "$(with_red)"
    [ "$(j .verdict)" = not_kept ] && [[ "$(j '.reasons | join(",")')" == *no_gate_evidence* ]] || { echo "[$f] $output" >&3; false; }
  done
  for f in '.dashboard_tests.alone = {}' '.dashboard_tests.alone["dashboard/src/routes/Queue.test.tsx"] = null'; do
    vgreen "$f"
    kept "$(with_red)"
    [ "$(j .verdict)" = not_kept ] && [[ "$(j '.reasons | join(",")')" == *test_inputs_unknown* ]] || { echo "[$f] $output" >&3; false; }
  done
}

@test "vitest kept: a red root with any case not passing is not kept (a failing table row prepended reuses the red title)" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  Q=dashboard/src/routes/Queue.test.tsx
  # At red: the original input is row 0 (already failing at base), the
  # prepended input row 1 is the new failure.
  vev ".dashboard_tests.base = {\"$Q\": {\"row 0\": \"failed\"}}
       | .dashboard_tests.cases = {\"$Q\": {\"row 0\": \"failed\", \"row 1\": \"failed\"}}"
  red; [ "$(j .verdict)" = red ] || { echo "$output" >&3; false; }
  [ "$(j '.failed_cases[] | tojson')" = '["row 1"]' ] || { echo "$output" >&3; false; }
  RED="$(head_sha)"
  commit_file "$WORK" dashboard/src/routes/Queue.tsx 'export const q = 2'
  # Only the original input fixed: row 1 passes, row 0 (now the new
  # reproducer) still fails.
  vgreen ".dashboard_tests.cases[\"$Q\"] = {\"row 0\": \"failed\", \"row 1\": \"passed\"}
          | .dashboard_tests.alone[\"$Q\"].cases = {\"row 0\": \"failed\", \"row 1\": \"passed\"}"
  kept "$(with_red)"
  [ "$(j .verdict)" = not_kept ] || { echo "$output" >&3; false; }
  [[ "$(j '.reasons | join(",")')" == *red_case_not_passing* ]] || { echo "$output" >&3; false; }
  [[ "$(j '.cases_not_passing | join(",")')" == *"row 0"* ]] || { echo "$output" >&3; false; }
  # The same holds for the root's isolated run: row 0 passing in the suite
  # but failing alone.
  vgreen ".dashboard_tests.cases[\"$Q\"] = {\"row 0\": \"passed\", \"row 1\": \"passed\"}
          | .dashboard_tests.alone[\"$Q\"].cases = {\"row 0\": \"failed\", \"row 1\": \"passed\"}"
  kept "$(with_red)"
  [ "$(j .verdict)" = not_kept ] || { echo "$output" >&3; false; }
  [[ "$(j '.cases_not_passing | join(",")')" == *"row 0"* ]] || { echo "$output" >&3; false; }
}

@test "vitest kept: a file added under a frozen path (a directory the config probed) is a test input change" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev '.dashboard_tests.inputs = ["dashboard/src/preview"]'; red; [ "$(j .verdict)" = red ] || { echo "$output" >&3; false; }
  RED="$(head_sha)"
  commit_file "$WORK" dashboard/src/routes/Queue.tsx 'export const q = 2'
  commit_file "$WORK" dashboard/src/preview/style.css 'a {}'
  vgreen '.dashboard_tests.inputs = ["dashboard/src/preview"]'
  kept "$(with_red)"
  [ "$(j .verdict)" = not_kept ] || { echo "$output" >&3; false; }
  [[ "$(j '.reasons | join(",")')" == *test_input_changed* ]] || { echo "$output" >&3; false; }
  # A sibling whose name merely starts the same way is not under it.
  git -C "$WORK" rm -q dashboard/src/preview/style.css; git -C "$WORK" commit -qm rm
  commit_file "$WORK" dashboard/src/preview2.css 'a {}'
  vgreen '.dashboard_tests.inputs = ["dashboard/src/preview"]'
  kept "$(with_red)"
  [[ "$(j '.reasons | join(",")')" != *test_input_changed* ]] || { echo "$output" >&3; false; }
}

@test "vitest kept: a red case passing in the full suite but failing or missing when its root runs alone at HEAD is not kept" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev; red; [ "$(j .verdict)" = red ] || { echo "$output" >&3; false; }
  RED="$(head_sha)"
  commit_file "$WORK" dashboard/src/routes/Queue.tsx 'export const q = 2'
  Q=dashboard/src/routes/Queue.test.tsx
  vgreen
  kept "$(with_red)"
  [ "$(j .verdict)" = kept ] || { echo "$output" >&3; false; }
  for c in '{"reaches the 101st task": "failed"}' '{}'; do
    vgreen ".dashboard_tests.alone[\"$Q\"].cases = $c"
    kept "$(with_red)"
    [ "$(j .verdict)" = not_kept ] || { echo "$c: $output" >&3; false; }
    [ "$(j '.reasons | join(",")')" = red_case_not_passing ] || { echo "$c: $output" >&3; false; }
  done
}

@test "vitest kept: a root whose HEAD run resolved an input outside dashboard/ is not kept" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev; red; [ "$(j .verdict)" = red ] || { echo "$output" >&3; false; }
  RED="$(head_sha)"
  commit_file "$WORK" examples/preview.go 'package examples'
  commit_file "$WORK" dashboard/src/routes/Queue.tsx 'export const q = 2'
  Q=dashboard/src/routes/Queue.test.tsx
  vgreen
  kept "$(with_red)"
  [ "$(j .verdict)" = kept ] || { echo "$output" >&3; false; }
  vgreen ".dashboard_tests.alone[\"$Q\"].outside = [\"../examples/preview.go\"]"
  kept "$(with_red)"
  [ "$(j .verdict)" = not_kept ] || { echo "$output" >&3; false; }
  [ "$(j '.reasons | join(",")')" = input_outside_dashboard ] || { echo "$output" >&3; false; }
}

@test "vitest kept: a red record without its inputs is not kept" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev
  red
  RED="$(head_sha)"
  commit_file "$WORK" dashboard/src/routes/Queue.tsx 'export const q = 2'
  vgreen
  r="$(with_red)"
  for v in del null '"x"'; do
    if [ "$v" = del ]; then f='del(.inputs)'; else f=".inputs = $v"; fi
    rf="$(find "$ARB_TRUSTED_ROOT" -name "$RED.json" | head -1)"
    [ -n "$rf" ] || { echo "no red record" >&3; false; }
    cp "$rf" "$rf.bak"; jq "$f" "$rf.bak" > "$rf"
    kept "$r"
    [ "$(j .verdict)" = not_kept ] || { echo "$v: st=$status rf=$rf out=$output err=${stderr:-}" >&3; false; }
    [[ "$(j '.reasons | join(",")')" == *red_inputs_unknown* ]] || { echo "$v: $output" >&3; false; }
    mv "$rf.bak" "$rf"
  done
  kept "$r"
  [ "$(j .verdict)" = kept ]
}

@test "vitest kept: a dashboard source fix alone is kept" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev
  red
  RED="$(head_sha)"
  commit_file "$WORK" dashboard/src/routes/Queue.tsx 'export const q = 2'
  vgreen
  kept "$(with_red)"
  [ "$(j .verdict)" = kept ]
}

# commit_link <repo> <path> <target>: a symbolic link, committed.
commit_link() { mkdir -p "$(dirname "$1/$2")"; ln -sfn "$3" "$1/$2"; git -C "$1" add "$2"; git -C "$1" commit -qm "link $2"; }

@test "vitest red and kept refuse while dashboard/ holds a symbolic link (an input reached through one is not frozen)" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  commit_link "$WORK" dashboard/src/routes/golden.css v1.css
  vev
  red
  [ "$(j .verdict)" = not_red ]
  [[ "$(j '.reasons | join(",")')" == *symlink_in_dashboard* ]] || { echo "$output" >&3; false; }
  git -C "$WORK" rm -q dashboard/src/routes/golden.css; git -C "$WORK" commit -qm unlink
  vev
  red
  [ "$(j .verdict)" = red ] || { echo "$output" >&3; false; }
  RED="$(head_sha)"
  commit_file "$WORK" dashboard/src/routes/Queue.tsx 'export const q = 2'
  commit_link "$WORK" dashboard/src/routes/golden.css v2.css
  vgreen
  kept "$(with_red)"
  [ "$(j .verdict)" = not_kept ]
  [[ "$(j '.reasons | join(",")')" == *symlink_in_dashboard* ]] || { echo "$output" >&3; false; }
}

@test "a Go-only plan is not refused for a symbolic link under dashboard/ (only a Vitest plan freezes dashboard/)" {
  commit_link "$WORK" dashboard/src/routes/golden.css v1.css
  git -C "$WORK" push -q origin HEAD:main
  BASE="$(head_sha)"
  PSHA="$(approve_plan "$T/plan.md" "$BASE" '{"root_tests":[{"dir":"pkg/a","name":"TestBug"}]}')"
  commit_file "$WORK" pkg/a/a_test.go "$ROOTSRC"
  ev
  red
  [ "$(j .verdict)" = red ] || { echo "$status $output ${stderr:-}" >&3; false; }
  [[ "$(j '.reasons | join(",")')" != *symlink_in_dashboard* ]]
}

@test "vitest: a *.test.ts root outside dashboard/ is a Go root (refused without the Go gates)" {
  vplan '{"root_tests":[{"dir":"pkg/a","name":"a.test.ts"}]}'
  commit_file "$WORK" pkg/a/a_test.go "$ROOTSRC"
  vev
  red
  [ "$status" -eq 3 ]
}

@test "vitest red refused: dashboard test results of the wrong shape" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev '.dashboard_tests.files = ["dashboard/src/routes/Queue.test.tsx"]'
  red
  [ "$status" -eq 3 ]
  vev '.dashboard_tests.tsc = true'
  red
  [ "$status" -eq 3 ]
}

@test "vitest not red: an untouched root file that fails, beside an unrelated test change" {
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  git -C "$WORK" push -q origin HEAD:main
  BASE="$(head_sha)"
  vplan
  commit_file "$WORK" dashboard/src/graph/G.test.ts 'export {}'
  vev
  red
  [ "$(j .verdict)" = not_red ]
  [ "$(j '.reasons | join(",")')" = root_test_not_changed ]
}

@test "vitest kept: a test setup, config, mock or package change after red is not kept" {
  for f in dashboard/src/test-setup.ts dashboard/vitest.config.ts dashboard/src/api/__mocks__/client.ts dashboard/package.json; do
    git -C "$WORK" checkout -q -B arb/fix-x "$BASE"
    vplan
    commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
    vev
    red
    [ "$(j .verdict)" = red ]
    RED="$(head_sha)"
    commit_file "$WORK" "$f" 'export {}'
    vgreen
    kept "$(with_red)"
    [ "$(j .verdict)" = not_kept ]
    [ "$(j '.touched | join(",")')" = "$f" ]
  done
}

@test "go-only red: a dashboard test file is not a test file without a Vitest root" {
  commit_file "$WORK" pkg/a/a_test.go "$ROOTSRC"
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  ev
  red
  [ "$(j .verdict)" = not_red ]
  [ "$(j '.reasons | join(",")')" = non_test_change ]
}

@test "go-only kept: a dashboard test change after red is a code change, kept" {
  red_commit
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  commit_file "$WORK" dashboard/src/test-setup.ts 'export {}'
  kept "$(with_red)"
  [ "$(j .verdict)" = kept ]
}

@test "vitest: a root under dashboard/ but outside src is not a Vitest root" {
  vplan '{"root_tests":[{"dir":"dashboard/tests","name":"Q.test.ts"}]}'
  commit_file "$WORK" dashboard/tests/Q.test.ts "$VSRC"
  vev '.dashboard_tests.files = {"dashboard/tests/Q.test.ts": "fail"}'
  red
  [ "$status" -eq 3 ]
}

@test "vitest red: records the failing cases of each root file" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev '.dashboard_tests.cases["dashboard/src/routes/Queue.test.tsx"]["smoke"] = "passed"'
  red
  [ "$(j .verdict)" = red ]
  [ "$(j '.failed_cases | tojson')" = '{"dashboard/src/routes/Queue.test.tsx":["reaches the 101st task"]}' ]
}

@test "vitest not red: a root file with no failed case name" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev '.dashboard_tests.cases = {}'
  red
  [ "$(j .verdict)" = not_red ]
  [ "$(j '.reasons | join(",")')" = root_test_not_failing ]
}

@test "vitest not red: a case name reported twice is ambiguous" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev '.dashboard_tests.cases["dashboard/src/routes/Queue.test.tsx"]["dup"] = "duplicate"'
  red
  [ "$(j .verdict)" = not_red ]
  [ "$(j '.reasons | join(",")')" = root_case_ambiguous ]
}

@test "vitest not red: a mode-only change of an existing root file" {
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  git -C "$WORK" push -q origin HEAD:main
  BASE="$(head_sha)"
  vplan
  chmod +x "$WORK/dashboard/src/routes/Queue.test.tsx"
  git -C "$WORK" commit -qam mode
  vev
  red
  [ "$(j .verdict)" = not_red ]
}

@test "vitest not red: a root file with a same-stem sibling" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  commit_file "$WORK" dashboard/src/routes/Queue.test.ts "$VSRC"
  vev
  red
  [ "$(j .verdict)" = not_red ]
  [ "$(j '.reasons | join(",")')" = root_test_not_defined ]
}

@test "vitest red: a fixture beside the root test may change with it" {
  vplan
  commit_file "$WORK" dashboard/src/routes/queueWorld.fixtures.ts 'export const w = 1'
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev
  red
  [ "$(j .verdict)" = red ]
}

vred() {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev
  red
  [ "$(j .verdict)" = red ]
  RED="$(head_sha)"
  commit_file "$WORK" dashboard/src/routes/Queue.tsx 'export const q = 2'
}

@test "vitest kept: a fixture changed after red is not kept" {
  vred
  commit_file "$WORK" dashboard/src/routes/queueWorld.fixtures.ts 'export const w = 2'
  vgreen
  kept "$(with_red)"
  [ "$(j .verdict)" = not_kept ]
  [ "$(j '.touched | join(",")')" = dashboard/src/routes/queueWorld.fixtures.ts ]
}

@test "vitest kept: a red case that did not pass at HEAD is not kept" {
  vred
  vgreen '.dashboard_tests.cases["dashboard/src/routes/Queue.test.tsx"]["reaches the 101st task"] = "skipped"'
  kept "$(with_red)"
  [ "$(j .verdict)" = not_kept ]
  [ "$(j '.reasons | join(",")')" = red_case_not_passing ]
  [ "$(j '.cases_not_passing | join(",")')" = "dashboard/src/routes/Queue.test.tsx > reaches the 101st task" ]
}

@test "vitest kept: a red case missing at HEAD (no longer collected) is not kept" {
  vred
  vgreen '.dashboard_tests.cases["dashboard/src/routes/Queue.test.tsx"] = {"smoke": "passed"}'
  kept "$(with_red)"
  [ "$(j .verdict)" = not_kept ]
  [ "$(j '.reasons | join(",")')" = red_case_not_passing ]
}

@test "vitest kept: no gate evidence for HEAD is not kept" {
  vred
  kept "$(with_red)"
  [ "$(j .verdict)" = not_kept ]
  [ "$(j '.reasons | join(",")')" = no_gate_evidence ]
}

@test "vitest: a root in a hidden directory, or a hidden root file, is not a Vitest root" {
  for p in "dashboard/src/.cases Q.test.ts" "dashboard/src/a/.b Q.test.ts" "dashboard/src .Q.test.ts"; do
    set -- $p
    vplan "{\"root_tests\":[{\"dir\":\"$1\",\"name\":\"$2\"}]}"
    commit_file "$WORK" "$1/$2" "$VSRC"
    vev ".dashboard_tests.files = {\"$1/$2\": \"fail\"}"
    red
    [ "$status" -eq 3 ] || { echo "$p" >&3; false; }
  done
}

@test "vitest kept: dashboard/src/__snapshots__/Q.test.ts.snap changed after red is not kept (frozen with the tests)" {
  vred
  commit_file "$WORK" dashboard/src/__snapshots__/Q.test.ts.snap 'export const w = 2'
  vgreen
  kept "$(with_red)"
  [ "$(j .verdict)" = not_kept ]
  [ "$(j '.touched | join(",")')" = dashboard/src/__snapshots__/Q.test.ts.snap ]
}

@test "vitest kept: dashboard/src/fixtures/w.ts changed after red is not kept (frozen with the tests)" {
  vred
  commit_file "$WORK" dashboard/src/fixtures/w.ts 'export const w = 2'
  vgreen
  kept "$(with_red)"
  [ "$(j .verdict)" = not_kept ]
  [ "$(j '.touched | join(",")')" = dashboard/src/fixtures/w.ts ]
}

@test "vitest kept: dashboard/src/routes/queueWorld.fixtures.js changed after red is not kept (frozen with the tests)" {
  vred
  commit_file "$WORK" dashboard/src/routes/queueWorld.fixtures.js 'export const w = 2'
  vgreen
  kept "$(with_red)"
  [ "$(j .verdict)" = not_kept ]
  [ "$(j '.touched | join(",")')" = dashboard/src/routes/queueWorld.fixtures.js ]
}

@test "vitest kept: dashboard/src/routes/queueFixtures.mjs changed after red is not kept (frozen with the tests)" {
  vred
  commit_file "$WORK" dashboard/src/routes/queueFixtures.mjs 'export const w = 2'
  vgreen
  kept "$(with_red)"
  [ "$(j .verdict)" = not_kept ]
  [ "$(j '.touched | join(",")')" = dashboard/src/routes/queueFixtures.mjs ]
}

@test "vitest not red: a root tsc did not check (typed lacks it)" {

  vplan '{"root_tests":[{"dir":"dashboard/src/bower_components","name":"Q.test.ts"}]}'
  commit_file "$WORK" dashboard/src/bower_components/Q.test.ts "$VSRC"
  vev '.dashboard_tests.files = {"dashboard/src/bower_components/Q.test.ts": "fail"} | .dashboard_tests.typed = []
       | .dashboard_tests.cases = {"dashboard/src/bower_components/Q.test.ts": {"[\"q\",\"bug\"]": "failed"}}'
  red
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = not_red ]
  [ "$(j '.reasons | join(",")')" = root_not_type_checked ]
}

@test "vitest: an ordinary file under a .test. directory is not a test file" {
  ( . "$LIB/trust.sh"; ! arb_is_dash_test_file dashboard/src/network.test.compat/client.ts &&
    arb_is_dash_test_file dashboard/src/network.test.compat/client.test.ts )
}

@test "vitest kept: an expected output file (toMatchFileSnapshot) changed after red is not kept" {
  vred
  commit_file "$WORK" dashboard/src/routes/expected/queue.txt 'rows: 101'
  vgreen
  kept "$(with_red)"
  [ "$(j .verdict)" = not_kept ]
  [ "$(j '.touched | join(",")')" = dashboard/src/routes/expected/queue.txt ]
}

@test "vitest kept: a production source or style change after red is kept" {
  vred
  commit_file "$WORK" dashboard/src/routes/QueueView.module.css '.a { color: red }'
  vgreen
  kept "$(with_red)"
  [ "$(j .verdict)" = kept ]
}

@test "vitest kept: an HTML expectation, or a data file outside dashboard/, changed after red is not kept" {
  vred
  commit_file "$WORK" dashboard/src/routes/expected/queue.html '<ul><li>101</li></ul>'
  vgreen
  kept "$(with_red)"
  [ "$(j .verdict)" = not_kept ]
  [ "$(j '.touched | join(",")')" = dashboard/src/routes/expected/queue.html ]
}

@test "vitest kept: a repository file outside dashboard/ that is not Go source changed after red is not kept" {
  vred
  commit_file "$WORK" testdata/queue-expected.txt 'rows: 101'
  vgreen
  kept "$(with_red)"
  [ "$(j .verdict)" = not_kept ]
  [ "$(j '.touched | join(",")')" = testdata/queue-expected.txt ]
}

@test "vitest kept: the test setup changed after red is not kept, though it is a .ts file under src" {
  vred
  commit_file "$WORK" dashboard/src/test-setup.ts 'export {}'
  vgreen
  kept "$(with_red)"
  [ "$(j .verdict)" = not_kept ]
}

@test "vitest not red: a root that suppresses type checking" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "// @ts-nocheck
$VSRC"
  vev '.dashboard_tests.flags = {"dashboard/src/routes/Queue.test.tsx": ["suppresses"]}'
  red
  [ "$(j .verdict)" = not_red ]
  [ "$(j '.reasons | join(",")')" = root_suppresses_type_checking ]
}

@test "vitest red: a failed base-tree lookup is an error, never an absent file" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev
  real="$(command -v git)"; mkdir -p "$T/gitwrap"
  cat > "$T/gitwrap/git" <<S
#!/bin/sh
case "\$*" in *"ls-tree $BASE -- dashboard/src/routes/Queue.test.tsx"*) exit 128 ;; esac
exec "$real" "\$@"
S
  chmod +x "$T/gitwrap/git"
  PATH="$T/gitwrap:$PATH" red
  [ "$status" -eq 1 ]
  [[ "$output" == *"cannot read dashboard/src/routes/Queue.test.tsx in the base"* ]] || [[ "${stderr:-}" == *"in the base"* ]]
}

@test "vitest kept: a dashboard script outside src changed after red is not kept (a test can import any file)" {
  vred
  commit_file "$WORK" dashboard/tools/expected.js 'export const rows = 101'
  vgreen
  kept "$(with_red)"
  [ "$(j .verdict)" = not_kept ]
  [ "$(j '.touched | join(",")')" = dashboard/tools/expected.js ]
}

@test "vitest not red: an expected failure or a file snapshot anywhere in the dashboard; a failed scan" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  for f in expected_fail file_snapshot unreadable; do
    vev ".dashboard_tests.flags = {\"dashboard/src/helper.ts\": [\"$f\"]}"
    red
    [ "$(j .verdict)" = not_red ] || { echo "$f" >&3; false; }
  done
  [ "$(j '.reasons | join(",")')" = dashboard_scan_incomplete ]
  # Another file's suppression does not touch the root.
  vev '.dashboard_tests.flags = {"dashboard/src/graph/x.test.tsx": ["suppresses"]}'
  red
  [ "$(j .verdict)" = red ]
}

@test "vitest red refuses gate evidence without scan flags" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev '.dashboard_tests.flags = "none"'
  red
  [ "$status" -eq 3 ]
  [[ "$stderr" == *"the dashboard gate must have run with test results"* ]]
}

@test "vitest kept: an expected failure at HEAD, or evidence without flags, is not kept" {
  vred
  commit_file "$WORK" dashboard/src/routes/Queue.tsx 'export const fixed = 1'
  vgreen '.dashboard_tests.flags = {"dashboard/src/helper.ts": ["expected_fail"]}'
  kept "$(with_red)"
  [ "$(j '.reasons | join(",")')" = expected_fail_in_dashboard ]
  vgreen '.dashboard_tests.flags = "none"'
  kept "$(with_red)"
  [ "$(j '.reasons | join(",")')" = no_gate_evidence ]
}

@test "vitest kept: the rebuilt bundle may change with the fix only when HEAD's embedded-dist gate passed" {
  vred
  commit_file "$WORK" dashboard/src/routes/Queue.tsx 'export const fixed = 1'
  commit_file "$WORK" adapter/dashboard/dist/assets/index.js 'bundle'
  vgreen '.gates["embedded-dist"] = {status: "pass"}'
  kept "$(with_red)"
  [ "$(j .verdict)" = kept ]
  for st in fail skipped; do
    vgreen ".gates[\"embedded-dist\"] = {status: \"$st\"}"
    kept "$(with_red)"
    [ "$(j .verdict)" = not_kept ]
    [ "$(j '.touched | join(",")')" = adapter/dashboard/dist/assets/index.js ]
  done
}

@test "vitest not red: a cleanup hook, a glob or an fs read in the root or a test file it changed; a reserved name anywhere" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  for row in "cleanup_hooks:cleanup_hook_in_reproduction" "glob:dynamic_inputs_in_reproduction" "fs:dynamic_inputs_in_reproduction" \
             "native_load:dynamic_inputs_in_reproduction"; do
    vev ".dashboard_tests.flags = {\"dashboard/src/routes/Queue.test.tsx\": [\"${row%%:*}\"]}"
    red
    [ "$(j '.reasons | join(",")')" = "${row#*:}" ] || { echo "$row: $output" >&3; false; }
  done
  commit_file "$WORK" dashboard/src/routes/fixtures/rows.ts 'export const rows = []'
  vev '.dashboard_tests.flags = {"dashboard/src/routes/fixtures/rows.ts": ["fs"]}'
  red
  [ "$(j '.reasons | join(",")')" = dynamic_inputs_in_reproduction ]
  # In an unrelated, unchanged file: not this reproduction's business.
  vev '.dashboard_tests.flags = {"dashboard/src/graph/Other.test.tsx": ["fs", "glob", "cleanup_hooks"]}'
  red
  [ "$(j .verdict)" = red ]
  vev '.dashboard_tests.flags = {"dashboard/src/graph/Other.test.tsx": ["reserved"]}'
  red
  [ "$(j '.reasons | join(",")')" = reserved_name_in_dashboard ]
}

@test "vitest kept: the red commit itself, rerun green (a flake), is not a fix" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev
  red
  [ "$(j .verdict)" = red ]
  RED="$(head_sha)"
  vgreen
  kept "$(with_red)"
  [ "$(j .verdict)" = not_kept ]
  [ "$(j '.reasons | join(",")')" = no_fix_change ]
  # A rebuilt bundle alone is no fix either.
  commit_file "$WORK" adapter/dashboard/dist/assets/index.js 'bundle'
  vgreen '.gates["embedded-dist"] = {status: "pass"}'
  kept "$(with_red)"
  [ "$(j '.reasons | join(",")')" = no_fix_change ]
}

@test "vitest kept: a file added after red that shadows a frozen directory index is touched" {
  vplan
  commit_file "$WORK" dashboard/src/routes/fixtures/index.ts 'export const rows = [1]'
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev
  red
  [ "$(j .verdict)" = red ]
  RED="$(head_sha)"
  commit_file "$WORK" dashboard/src/routes/Queue.tsx 'export const q = 2'
  commit_file "$WORK" dashboard/src/routes/fixtures.ts 'export const rows = [2]'
  vgreen
  kept "$(with_red)"
  [ "$(j .verdict)" = not_kept ]
  [ "$(j '.touched | join(",")')" = dashboard/src/routes/fixtures.ts ]
}

@test "vitest kept: a same-stem sibling added after red is touched and no fix" {
  commit_file "$WORK" dashboard/src/routes/Queue.tsx 'export const q = 1'
  git -C "$WORK" push -q origin HEAD:main
  BASE="$(head_sha)"
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev
  red
  [ "$(j .verdict)" = red ]
  RED="$(head_sha)"
  commit_file "$WORK" dashboard/src/routes/Queue.ts 'export const q = 2'
  vgreen
  kept "$(with_red)"
  [ "$(j '.touched | join(",")')" = dashboard/src/routes/Queue.ts ]
  [ "$(j '.reasons | join(",")')" = "test_changed,no_fix_change" ]
}

@test "vitest kept: a new unrelated source file with the fix is kept" {
  vred
  commit_file "$WORK" dashboard/src/routes/QueueHelpers.ts 'export const h = 1'
  vgreen
  kept "$(with_red)"
  [ "$(j .verdict)" = kept ]
}

@test "vitest kept: a mode-only change to a production file is no fix; a content change is" {
  commit_file "$WORK" dashboard/src/routes/Queue.tsx 'export const q = 1'
  git -C "$WORK" push -q origin HEAD:main
  BASE="$(head_sha)"
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev
  red
  [ "$(j .verdict)" = red ]
  RED="$(head_sha)"
  chmod +x "$WORK/dashboard/src/routes/Queue.tsx"
  git -C "$WORK" add -A; git -C "$WORK" commit -q -m mode
  vgreen
  kept "$(with_red)"
  [ "$(j '.reasons | join(",")')" = no_fix_change ]
  commit_file "$WORK" dashboard/src/routes/Queue.tsx 'export const q = 2'
  vgreen
  kept "$(with_red)"
  [ "$(j .verdict)" = kept ]
}

@test "vitest kept: a test input changed since red (what only tests load) is touched; unknown inputs are no evidence" {
  vred
  vgreen '.dashboard_tests.inputs = ["dashboard/src/routes/expected/queue.css"]'
  kept "$(with_red)"
  [ "$(j .verdict)" = kept ]
  commit_file "$WORK" dashboard/src/routes/expected/queue.css '.q{}'
  vgreen '.dashboard_tests.inputs = ["dashboard/src/routes/expected/queue.css"]'
  kept "$(with_red)"
  [ "$(j '.reasons | join(",")')" = test_input_changed ]
  [[ "$(j '.touched | join(",")')" == *dashboard/src/routes/expected/queue.css* ]]
  vgreen '.dashboard_tests.inputs = null'
  kept "$(with_red)"
  [[ "$(j '.reasons | join(",")')" == *test_inputs_unknown* ]]
}

@test "vitest kept: a fix outside the approved scope_paths is no fix; a reserved name is refused" {
  vplan '{"root_tests":[{"dir":"dashboard/src/routes","name":"Queue.test.tsx"}],"scope_paths":["dashboard/src/routes/Queue.tsx"]}'
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev
  red
  [ "$(j .verdict)" = red ]
  RED="$(head_sha)"
  commit_file "$WORK" dashboard/src/graph/Other.ts 'export const o = 1 // tidy'
  vgreen
  kept "$(with_red)"
  [ "$(j '.reasons | join(",")')" = no_fix_change ]
  commit_file "$WORK" dashboard/src/routes/Queue.tsx 'export const q = 3'
  vgreen
  kept "$(with_red)"
  [ "$(j .verdict)" = kept ]
  vgreen '.dashboard_tests.flags = {"dashboard/src/graph/Other.test.tsx": ["reserved"]}'
  kept "$(with_red)"
  [ "$(j '.reasons | join(",")')" = reserved_name_in_dashboard ]
}

@test "vitest not red: a dynamic input or cleanup hook anywhere the root's run loaded, setup files included; an unknown run is no evidence" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  Q=dashboard/src/routes/Queue.test.tsx
  for m in dashboard/src/test-utils/load.ts dashboard/src/test-setup.ts; do
    for fl in fs glob cleanup_hooks; do
      vev ".dashboard_tests.flags = {\"$m\": [\"$fl\"]}
           | .dashboard_tests.alone = {\"$Q\": {loaded: [\"$Q\", \"$m\"], inputs: [], outside: []}}"
      red
      [ "$(j .verdict)" = not_red ] || { echo "$m $fl: $output" >&3; false; }
    done
  done
  # Not loaded by the run of the root: not this reproduction's business.
  vev ".dashboard_tests.flags = {\"dashboard/src/test-utils/load.ts\": [\"fs\"]}
       | .dashboard_tests.alone = {\"$Q\": {loaded: [\"$Q\"], inputs: [], outside: []}}"
  red
  [ "$(j .verdict)" = red ]
  for a in null '{}' "{\"$Q\": null}"; do
    vev ".dashboard_tests.alone = $a"
    red
    [ "$(j '.reasons | join(",")')" = test_inputs_unknown ] || { echo "$a: $output" >&3; false; }
  done
  # A script outside dashboard/src is never scanned.
  vev ".dashboard_tests.alone = {\"$Q\": {loaded: [\"$Q\", \"dashboard/test-utils/load.ts\"], inputs: [], outside: []}}"
  red
  [ "$(j '.reasons | join(",")')" = helper_not_scanned ] || { echo "$output" >&3; false; }
  # A data file outside src is an input, frozen, not a scan gap.
  vev ".dashboard_tests.alone = {\"$Q\": {loaded: [\"$Q\", \"dashboard/test-data/rows.json\"], inputs: [\"dashboard/test-data/rows.json\"], outside: []}}
       | .dashboard_tests.inputs = [\"dashboard/test-data/rows.json\"]"
  red
  [ "$(j .verdict)" = red ] || { echo "$output" >&3; false; }
  # Anything the run resolved outside dashboard/ is refused.
  vev ".dashboard_tests.alone = {\"$Q\": {loaded: [\"$Q\"], inputs: [], outside: [\"../examples/preview.go\"]}}"
  red
  [ "$(j '.reasons | join(",")')" = input_outside_dashboard ] || { echo "$output" >&3; false; }
}

@test "vitest not red: a case that did not pass at base (unverified, skipped, todo) and is gone now leaves the base unknown" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  for st in unverified skipped todo; do
    vev ".dashboard_tests.base = {\"dashboard/src/routes/Queue.test.tsx\": {\"retried name\": \"$st\"}}"
    red
    [ "$(j .verdict)" = not_red ] && [[ "$(j '.reasons | join(",")')" == *base_case_vanished* ]] || { echo "$st: $output" >&3; false; }
  done
}

@test "vitest not red: a new root beside a modified existing dashboard test file (a case moved out, the file kept)" {
  commit_file "$WORK" dashboard/src/routes/Old.test.tsx "$VSRC"
  git -C "$WORK" push -q origin HEAD:main
  BASE="$(head_sha)"
  vplan
  commit_file "$WORK" dashboard/src/routes/Old.test.tsx "import { it } from 'vitest'
it('kept', () => {})"
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev '.dashboard_tests.files["dashboard/src/routes/Old.test.tsx"] = "pass"'
  red
  [ "$(j .verdict)" = not_red ] || { echo "$output" >&3; false; }
  [[ "$(j '.reasons | join(",")')" == *ambiguous_test_move* ]] || { echo "$output" >&3; false; }
}

@test "vitest not red: a case moved between two dashboard test files that both existed at base" {
  commit_file "$WORK" dashboard/src/routes/Old.test.tsx "$VSRC"
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "import { it } from 'vitest'
it('other', () => {})"
  git -C "$WORK" push -q origin HEAD:main
  BASE="$(head_sha)"
  vplan
  # The failing case leaves Old for Queue; Old is left with a passing one.
  commit_file "$WORK" dashboard/src/routes/Old.test.tsx "import { it } from 'vitest'
it('kept', () => {})"
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  git -C "$WORK" cat-file -e "$BASE:dashboard/src/routes/Queue.test.tsx"
  vev '.dashboard_tests.files["dashboard/src/routes/Old.test.tsx"] = "pass" | .dashboard_tests.base["dashboard/src/routes/Queue.test.tsx"] = {"other": "passed"}'
  red
  [ "$(j .verdict)" = not_red ] || { echo "$output" >&3; false; }
  [[ "$(j '.reasons | join(",")')" == *ambiguous_test_move* ]] || { echo "$output" >&3; false; }
}

@test "vitest not red: a dashboard test file the commit deletes or moves could carry an old failure" {
  commit_file "$WORK" dashboard/src/routes/Old.test.tsx "$VSRC"
  BASE="$(head_sha)"; git -C "$WORK" push -q "$T/origin.git" HEAD:main 2>/dev/null || true
  vplan
  git -C "$WORK" mv dashboard/src/routes/Old.test.tsx dashboard/src/routes/Queue.test.tsx
  git -C "$WORK" commit -qm "move"
  vev
  red
  [ "$(j .verdict)" = not_red ]
  [[ "$(j '.reasons | join(",")')" == *test_file_removed* ]] || { echo "$output" >&3; false; }
}

@test "vitest not red: a case that fails in the full suite but passes when the root runs alone (like the base run) is no reproduction" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  Q=dashboard/src/routes/Queue.test.tsx
  for st in passed failed_outside_body unverified; do
    vev ".dashboard_tests.base = {\"$Q\": {\"reaches the 101st task\": \"passed\"}}
         | .dashboard_tests.alone = {\"$Q\": {loaded: [\"$Q\"], inputs: [], outside: [], cases: {\"reaches the 101st task\": \"$st\"}}}"
    red
    [ "$(j .verdict)" = not_red ] || { echo "$st: $output" >&3; false; }
    [[ "$(j '.reasons | join(",")')" == *root_fails_only_in_suite* ]] || { echo "$st: $output" >&3; false; }
  done
  # An alone record without its cases is no evidence.
  vev ".dashboard_tests.alone = {\"$Q\": {loaded: [\"$Q\"], inputs: [], outside: [], cases: null}}"
  red
  [[ "$(j '.reasons | join(",")')" == *test_inputs_unknown* ]] || { echo "$output" >&3; false; }
  # Failing alone too: red.
  vev ".dashboard_tests.base = {\"$Q\": {\"reaches the 101st task\": \"passed\"}}"
  red
  [ "$(j .verdict)" = red ] || { echo "$output" >&3; false; }
}

@test "vitest not red: a failure under a title that passed at base, beside a base title that proved nothing (rows reordered, a retry removed)" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev '.dashboard_tests.base = {"dashboard/src/routes/Queue.test.tsx": {"row 0": "unverified", "row 1": "passed"}}
       | .dashboard_tests.cases = {"dashboard/src/routes/Queue.test.tsx": {"row 0": "passed", "row 1": "failed"}}'
  red
  [ "$(j .verdict)" = not_red ] || { echo "$output" >&3; false; }
  [[ "$(j '.reasons | join(",")')" == *base_run_unknown* ]] || { echo "$output" >&3; false; }
}

@test "vitest not red: a new-title failure beside a base title that proved nothing (a duplicate renamed) leaves the base unknown" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev '.dashboard_tests.base = {"dashboard/src/routes/Queue.test.tsx": {"row": "unverified"}}
       | .dashboard_tests.cases = {"dashboard/src/routes/Queue.test.tsx": {"row": "passed", "row 2": "failed"}}'
  red
  [ "$(j .verdict)" = not_red ] || { echo "$output" >&3; false; }
  [[ "$(j '.reasons | join(",")')" == *base_run_unknown* ]] || { echo "$output" >&3; false; }
  # A base whose every title proved its state: red.
  vev '.dashboard_tests.base = {"dashboard/src/routes/Queue.test.tsx": {"row": "passed"}}
       | .dashboard_tests.cases = {"dashboard/src/routes/Queue.test.tsx": {"row": "passed", "row 2": "failed"}}'
  red
  [ "$(j .verdict)" = red ] || { echo "$output" >&3; false; }
}

@test "vitest not red: two roots where one had a failing base case (an old failure could move between them under a reused title)" {
  vplan '{"root_tests":[{"dir":"dashboard/src/routes","name":"Queue.test.tsx"},{"dir":"dashboard/src/routes","name":"B.test.tsx"}],"scope_paths":["dashboard/src/","adapter/dashboard/dist/"]}'
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  commit_file "$WORK" dashboard/src/routes/B.test.tsx "$VSRC"
  A=dashboard/src/routes/Queue.test.tsx; B=dashboard/src/routes/B.test.tsx
  f=".dashboard_tests.files = {\"$A\": \"fail\", \"$B\": \"fail\"}
     | .dashboard_tests.cases = {\"$A\": {\"row 0\": \"failed\", \"row 1\": \"failed\"}, \"$B\": {\"row 0\": \"failed\"}}"
  vev "$f | .dashboard_tests.base = {\"$A\": {\"row 0\": \"failed\"}, \"$B\": {}}"
  red
  [ "$(j .verdict)" = not_red ] || { echo "$output" >&3; false; }
  [[ "$(j '.reasons | join(",")')" == *ambiguous_test_move* ]] || { echo "$output" >&3; false; }
  # Two roots whose base runs passed whole: no such move.
  vev "$f | .dashboard_tests.base = {\"$A\": {\"other\": \"passed\"}, \"$B\": {}}"
  red
  [[ "$(j '.reasons | join(",")')" != *ambiguous_test_move* ]] || { echo "$output" >&3; false; }
}

@test "vitest not red: a failure under a new title while a base failure now passes (a table row prepended) is ambiguous" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev '.dashboard_tests.base = {"dashboard/src/routes/Queue.test.tsx": {"row 0": "failed"}}
       | .dashboard_tests.cases = {"dashboard/src/routes/Queue.test.tsx": {"row 0": "passed", "row 1": "failed"}}'
  red
  [ "$(j .verdict)" = not_red ] || { echo "$output" >&3; false; }
  [[ "$(j '.reasons | join(",")')" == *base_failure_moved* ]] || { echo "$output" >&3; false; }
  # The isolated HEAD run counts too: row 0 failing in the suite (state an
  # earlier file left) but passing alone is the same ambiguity.
  vev '.dashboard_tests.base = {"dashboard/src/routes/Queue.test.tsx": {"row 0": "failed"}}
       | .dashboard_tests.cases = {"dashboard/src/routes/Queue.test.tsx": {"row 0": "failed", "row 1": "failed"}}
       | .dashboard_tests.alone = {"dashboard/src/routes/Queue.test.tsx": {loaded: ["dashboard/src/routes/Queue.test.tsx"], inputs: [], outside: [], cases: {"row 0": "passed", "row 1": "failed"}}}'
  red
  [ "$(j .verdict)" = not_red ] || { echo "$output" >&3; false; }
  [[ "$(j '.reasons | join(",")')" == *base_failure_moved* ]] || { echo "$output" >&3; false; }
  # So is a base failure gone from the isolated run only.
  vev '.dashboard_tests.base = {"dashboard/src/routes/Queue.test.tsx": {"row 0": "failed"}}
       | .dashboard_tests.cases = {"dashboard/src/routes/Queue.test.tsx": {"row 0": "failed", "row 1": "failed"}}
       | .dashboard_tests.alone = {"dashboard/src/routes/Queue.test.tsx": {loaded: ["dashboard/src/routes/Queue.test.tsx"], inputs: [], outside: [], cases: {"row 1": "failed"}}}'
  red
  [[ "$(j '.reasons | join(",")')" == *base_case_vanished* ]] || { echo "$output" >&3; false; }
  # A base failure still failing is the old failure, and never this rule's.
  vev '.dashboard_tests.base = {"dashboard/src/routes/Queue.test.tsx": {"row 0": "failed"}}
       | .dashboard_tests.cases = {"dashboard/src/routes/Queue.test.tsx": {"row 0": "failed", "row 1": "failed"}}'
  red
  [[ "$(j '.reasons | join(",")')" != *base_failure_moved* ]] || { echo "$output" >&3; false; }
}

@test "vitest not red: a test file Vitest collects outside dashboard/src (testdata) moved or edited into a root could carry an old failure" {
  commit_file "$WORK" dashboard/testdata/Old.test.ts "$VSRC"
  git -C "$WORK" push -q origin HEAD:main
  BASE="$(head_sha)"
  vplan
  git -C "$WORK" rm -q dashboard/testdata/Old.test.ts
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev
  red
  [ "$(j .verdict)" = not_red ] || { echo "$output" >&3; false; }
  [[ "$(j '.reasons | join(",")')" == *test_file_removed* ]] || { echo "$output" >&3; false; }
}

@test "vitest not red: a donor kept at HEAD that gave up its failing case (a testdata test file edited, or a table's rows file)" {
  commit_file "$WORK" dashboard/testdata/Old.test.ts "$VSRC"
  commit_file "$WORK" dashboard/src/testdata/rows.json '[{"n": 1}, {"n": 2}]'
  git -C "$WORK" push -q origin HEAD:main
  BASE="$(head_sha)"
  vplan
  for edit in "dashboard/testdata/Old.test.ts:import { it } from 'vitest'
it('kept', () => {})" 'dashboard/src/testdata/rows.json:[{"n": 1}]'; do
    git -C "$WORK" reset -q --hard "$BASE"
    commit_file "$WORK" "${edit%%:*}" "${edit#*:}"
    commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
    git -C "$WORK" cat-file -e "HEAD:${edit%%:*}"
    vev
    red
    [ "$(j .verdict)" = not_red ] || { echo "${edit%%:*}: $output" >&3; false; }
    [[ "$(j '.reasons | join(",")')" == *ambiguous_test_move* ]] || { echo "${edit%%:*}: $output" >&3; false; }
  done
}

@test "vitest not red: a case that failed at base and is gone now (a describe renamed) leaves the base unknown" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev '.dashboard_tests.base = {"dashboard/src/routes/Queue.test.tsx": {"old name": "failed"}}'
  red
  [ "$(j .verdict)" = not_red ] || { echo "$output" >&3; false; }
  [[ "$(j '.reasons | join(",")')" == *base_case_vanished* ]] || { echo "$output" >&3; false; }
  # A case that passed at base and is gone is no such risk.
  vev '.dashboard_tests.base = {"dashboard/src/routes/Queue.test.tsx": {"old name": "passed"}}'
  red
  [ "$(j .verdict)" = red ] || { echo "$output" >&3; false; }
}

@test "vitest not red: a case that already failed at base is no reproduction; an unknown base run is no evidence" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev '.dashboard_tests.base = {"dashboard/src/routes/Queue.test.tsx": {"reaches the 101st task": "failed"}}'
  red
  [ "$(j .verdict)" = not_red ]
  [ "$(j '.reasons | join(",")')" = no_new_failure ]
  # A new failing case beside the old one reproduces, and only it is recorded.
  vev '.dashboard_tests.base = {"dashboard/src/routes/Queue.test.tsx": {"reaches the 101st task": "failed", "new": "passed"}}
       | .dashboard_tests.cases["dashboard/src/routes/Queue.test.tsx"]["new"] = "failed"'
  red
  [ "$(j .verdict)" = red ]
  [ "$(printf '%s' "$output" | jq -c '.failed_cases["dashboard/src/routes/Queue.test.tsx"]')" = '["new"]' ]
  vev '.dashboard_tests.base = {"dashboard/src/routes/Queue.test.tsx": null}'
  red
  [ "$(j '.reasons | join(",")')" = base_run_unknown ]
  vev '.dashboard_tests.base = {}'
  red
  [ "$(j '.reasons | join(",")')" = base_run_unknown ]
  # A case unverified at base (it was retried there) or skipped there proves
  # nothing: its failure now is not credited, and the base is unknown.
  for s in unverified skipped; do
    vev ".dashboard_tests.base = {\"dashboard/src/routes/Queue.test.tsx\": {\"reaches the 101st task\": \"$s\"}}"
    red
    [ "$(j .verdict)" = not_red ]
    [[ "$(j '.reasons | join(",")')" == *base_run_unknown* ]] || { echo "$s: $output" >&3; false; }
    [ "$(printf '%s' "$output" | jq -c '.failed_cases["dashboard/src/routes/Queue.test.tsx"]')" = '[]' ] || { echo "$s: $output" >&3; false; }
  done
}

@test "vitest kept: an input of the red run is frozen though the head run no longer loads it" {
  vplan
  commit_file "$WORK" dashboard/src/routes/Queue.test.tsx "$VSRC"
  vev '.dashboard_tests.inputs = ["dashboard/src/routes/queueText.ts"]'
  red
  [ "$(j .verdict)" = red ]
  [ "$(printf '%s' "$output" | jq -c .inputs)" = '["dashboard/src/routes/queueText.ts"]' ]
  RED="$(head_sha)"
  commit_file "$WORK" dashboard/src/routes/Queue.tsx 'export const q = 2'
  commit_file "$WORK" dashboard/src/routes/queueText.ts 'export const t = 2'
  # (a .ts file a test loads ?raw: a fix source by name, frozen as an input)
  vgreen '.dashboard_tests.inputs = []'
  kept "$(with_red)"
  [ "$(j '.reasons | join(",")')" = test_input_changed ]
  [[ "$(j '.touched | join(",")')" == *dashboard/src/routes/queueText.ts* ]]
}

@test "kept: a failed blob lookup is an error, never a content change" {
  vred
  real="$(command -v git)"; mkdir -p "$T/gitwrap"
  cat > "$T/gitwrap/git" <<S
#!/bin/sh
case "\$*" in *"ls-tree $RED -- dashboard/src/routes/Queue.tsx"*) exit 128 ;; esac
exec "$real" "\$@"
S
  chmod +x "$T/gitwrap/git"
  vgreen
  PATH="$T/gitwrap:$PATH" kept "$(with_red)"
  [ "$status" -eq 1 ]
  [ -z "$output" ]
  [[ "$stderr" == *"cannot read dashboard/src/routes/Queue.tsx in $RED"* ]]
}

@test "kept: a large change set goes through files, not arguments" {
  red_commit
  for i in $(seq 1 3000); do mkdir -p "$WORK/pkg/big/d$i"; printf 'package d // %s\n' "$(head -c 200 /dev/zero | tr '\0' x)" > "$WORK/pkg/big/d$i/f_with_a_rather_long_name_$i.go"; done
  git -C "$WORK" add -A; git -C "$WORK" commit -qm big
  kept "$(with_red)"
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = kept ]
}

@test "red: a large test change goes through files, not arguments" {
  commit_file "$WORK" pkg/a/a_test.go "$ROOTSRC"
  for i in $(seq 1 3000); do mkdir -p "$WORK/pkg/big/d$i"; printf 'package d\n' > "$WORK/pkg/big/d$i/f_with_a_rather_long_name_${i}_test.go"; done
  git -C "$WORK" add -A; git -C "$WORK" commit -qm big
  ev
  red
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = red ]
}
