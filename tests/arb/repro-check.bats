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

# --- test-defect plans (decision 0066) -------------------------------------

# defect_setup: the root test is already on the base (a flaky test), and the
# approved record is a test_defect plan bound to pkg/a/a_test.go.
defect_setup() {
  commit_file "$WORK" pkg/a/a_test.go "$ROOTSRC"
  git -C "$WORK" push -q origin HEAD:main
  BASE="$(head_sha)"
  printf -- '---\nslice: FIX-2\n---\n' > "$T/plan.md"
  PSHA="$(approve_plan "$T/plan.md" "$BASE" '{"root_tests":[{"dir":"pkg/a","name":"TestBug"}],"test_defect":true,"test_file":"pkg/a/a_test.go"}')"
}
# rep <passed> <failed> [jq-filter]: repeat.json for HEAD, as gates.sh --repeat writes it.
rep() {
  local h; h="$(head_sha)"
  mkdir -p "$T/trusted/evidence/run-0001/$h"
  jq -n --arg h "$h" --arg b "$BASE" --arg p "$PSHA" --argjson ps "$1" --argjson f "$2" '
    {head_sha:$h, base_sha:$b, run_id:"run-0001", runner:"container", plan_sha256:$p,
     root:{dir:"pkg/a", name:"TestBug"}, count:20, complete:($ps + $f), passed:$ps, failed:$f,
     incomplete:(20 - $ps - $f), semaphore_wait_seconds:0}' | jq "${3:-.}" > "$T/trusted/evidence/run-0001/$h/repeat.json"
}
defect_red() { defect_setup; rep 18 2; red; [ "$(j .verdict)" = red ]; RED="$(head_sha)"; }
FLAKY_FIX='package a

import "testing"

func TestBug(t *testing.T) { t.Parallel() }'

@test "defect red: the base with a failing repeat is red" {
  defect_setup; rep 18 2
  red
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = red ]
  [ "$(j .test_file)" = pkg/a/a_test.go ]
  jq -e '.verdict == "red"' "$T/trusted/evidence/run-0001/repro/$(head_sha).json"
}

@test "defect red: twenty passing runs are not reproduced" {
  defect_setup; rep 20 0
  red
  [ "$(j .verdict)" = not_red ]
  [ "$(j '.reasons | join(",")')" = not_reproduced ]
}

@test "defect red: commits past the base are not red, before any evidence" {
  defect_setup
  commit_file "$WORK" pkg/a/other_test.go 'package a'
  red
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = not_red ]
  [ "$(j '.reasons | join(",")')" = not_at_base ]
}

@test "defect red: evidence that does not match is refused" {
  defect_setup
  for f in '.head_sha = "x"' '.base_sha = "x"' '.run_id = "run-0002"' '.runner = "host"' '.plan_sha256 = "x"' \
           '.root.name = "TestOther"' '.root.dir = "pkg/b"' '.count = 19' '.complete = 19' '.passed = 17' \
           '.complete = 1 | .passed = 0 | .failed = 1 | .incomplete = 19' \
           '.complete = 0 | .passed = 0 | .failed = 0 | .incomplete = 20' \
           '.count = 21 | .incomplete = 1' '.incomplete = 1'; do
    rep 18 2 "$f"
    red
    [ "$status" -eq 3 ]
  done
  rm "$T/trusted/evidence/run-0001/$(head_sha)/repeat.json"
  red
  [ "$status" -eq 3 ]
}

@test "defect red: evidence on stdin is ignored" {
  defect_setup; rep 20 0
  red '. + {repeat: {failed: 5, complete: 20}, verdict: "red"}'
  [ "$(j .verdict)" = not_red ]
}

@test "defect kept: only the test file changed, twenty green" {
  defect_red
  commit_file "$WORK" pkg/a/a_test.go "$FLAKY_FIX"
  rep 20 0
  kept "$(with_red)"
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = kept ]
}

@test "defect kept: an unchanged head or an empty commit is not kept" {
  defect_red
  rep 20 0
  kept "$(with_red)"
  [ "$(j '.reasons | join(",")')" = test_file_unchanged ]
  git -C "$WORK" commit -q --allow-empty -m empty
  rep 20 0
  kept "$(with_red)"
  [ "$(j '.reasons | join(",")')" = test_file_unchanged ]
}

@test "defect kept: a production file or another test file is outside the test file" {
  defect_red
  commit_file "$WORK" pkg/a/a_test.go "$FLAKY_FIX"
  commit_file "$WORK" pkg/a/a.go 'package a // changed'
  rep 20 0
  kept "$(with_red)"
  [ "$(j .verdict)" = not_kept ]
  [ "$(j '.reasons | join(",")')" = outside_test_file ]
  [ "$(j '.touched | join(",")')" = pkg/a/a.go ]
  git -C "$WORK" reset -q --hard HEAD~1
  commit_file "$WORK" pkg/a/b_test.go 'package a'
  rep 20 0
  kept "$(with_red)"
  [ "$(j '.reasons | join(",")')" = outside_test_file ]
}

@test "defect kept: a renamed root test is not defined, even with every run incomplete" {
  defect_red
  commit_file "$WORK" pkg/a/a_test.go 'package a

import "testing"

func TestBugRenamed(t *testing.T) {}'
  rep 0 0
  kept "$(with_red)"
  [ "$status" -eq 0 ]
  [ "$(j '.reasons | join(",")')" = root_test_not_defined ]
}

@test "defect kept: one failing run of twenty is not green" {
  defect_red
  commit_file "$WORK" pkg/a/a_test.go "$FLAKY_FIX"
  rep 19 1
  kept "$(with_red)"
  [ "$(j '.reasons | join(",")')" = repeat_not_green ]
}

@test "defect kept: evidence for another commit or incomplete is refused, stdin ignored" {
  defect_red
  commit_file "$WORK" pkg/a/a_test.go "$FLAKY_FIX"
  rep 20 0 '.head_sha = "x"'
  kept "$(with_red)"
  [ "$status" -eq 3 ]
  rep 19 0
  kept "$(with_red) | . + {repeat: {passed: 20, complete: 20}}"
  [ "$status" -eq 3 ]
}

@test "defect: repeat evidence with more than one object is refused" {
  defect_setup
  rep 20 0
  f="$T/trusted/evidence/run-0001/$(head_sha)/repeat.json"
  cat "$f" "$f" > "$T/two.json"; mv "$T/two.json" "$f"
  red
  [ "$status" -eq 3 ]
}

@test "defect kept: a production edit committed and then reverted is outside the test file" {
  defect_red
  commit_file "$WORK" pkg/a/a.go 'package a // changed'
  commit_file "$WORK" pkg/a/a.go 'package a'
  commit_file "$WORK" pkg/a/a_test.go "$FLAKY_FIX"
  rep 20 0
  kept "$(with_red)"
  [ "$(j .verdict)" = not_kept ]
  [ "$(j '.reasons | join(",")')" = outside_test_file ]
  [ "$(j '.touched | join(",")')" = pkg/a/a.go ]
}

@test "kept writes the change from the trusted repo for the judges" {
  defect_red
  commit_file "$WORK" pkg/a/a_test.go "$FLAKY_FIX"
  rep 20 0
  kept "$(with_red)"
  [ "$(j .verdict)" = kept ]
  d="$(j .diff_file)"
  [ "$d" = "$T/trusted/evidence/run-0001/$(head_sha)/change.diff" ]
  grep -q 't.Parallel()' "$d"
}

@test "kept writes the trusted change for plain plans too" {
  red_commit
  commit_file "$WORK" pkg/a/a.go 'package a // fixed'
  kept "$(with_red)"
  [ "$(j .verdict)" = kept ]
  grep -q 'fixed' "$(j .diff_file)"
}

@test "kept refuses when the workspace top level holds anything but src/ and work/ (judges start there)" {
  defect_red
  commit_file "$WORK" pkg/a/a_test.go "$FLAKY_FIX"
  rep 20 0
  for f in AGENTS.md .codex; do
    mkdir -p "$WS/src"
    if [ "$f" = .codex ]; then mkdir "$WS/.codex"; else echo hi > "$WS/$f"; fi
    kept "$(with_red)"
    [ "$status" -eq 3 ]
    rm -rf "${WS:?}/$f"
  done
}

@test "defect kept records a trusted kept verdict for the head" {
  defect_red
  commit_file "$WORK" pkg/a/a_test.go "$FLAKY_FIX"
  rep 20 0
  kept "$(with_red)"
  [ "$(j .verdict)" = kept ]
  rec="$T/trusted/evidence/run-0001/repro/kept-$(head_sha).json"
  [ "$(jq -r '.verdict + " " + .head_sha + " " + .red_sha + " " + .run_id' "$rec")" = "kept $(head_sha) $RED run-0001" ]
  [ "$(jq -r .test_defect "$rec")" = true ]
}

@test "defect kept records nothing when not kept" {
  defect_red
  commit_file "$WORK" pkg/a/a.go 'package a // changed'
  rep 20 0
  kept "$(with_red)"
  [ "$(j .verdict)" = not_kept ]
  [ ! -e "$T/trusted/evidence/run-0001/repro/kept-$(head_sha).json" ]
}

@test "defect kept: a reverted path with a control character in its name refuses" {
  defect_red
  nl='pkg/a/a_test.go
'
  commit_file "$WORK" "$nl" 'x'
  git -C "$WORK" rm -q "$nl" && git -C "$WORK" commit -q -m revert
  commit_file "$WORK" pkg/a/a_test.go "$FLAKY_FIX"
  rep 20 0
  kept "$(with_red)"
  [ "$status" -eq 3 ]
}

@test "defect kept: a reverted path that is not UTF-8 is still outside the test file" {
  defect_red
  bad="$(printf 'pkg/a/\377.go')"
  commit_file "$WORK" "$bad" 'package a'
  git -C "$WORK" rm -q "$bad" && git -C "$WORK" commit -q -m revert
  commit_file "$WORK" pkg/a/a_test.go "$FLAKY_FIX"
  rep 20 0
  LC_ALL=C.UTF-8 kept "$(with_red)"
  [ "$(j .verdict)" = not_kept ]
  [ "$(j '.reasons | join(",")')" = outside_test_file ]
}
