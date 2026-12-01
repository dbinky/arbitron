#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers

setup() {
  arb_setup
  SHARED="$(cd "$BATS_TEST_DIRNAME/../../samples/_lib" && pwd)/tamper-gate.sh"
  WORK="$T/work"
  WS="$T/ws"
  mkdir -p "$WS"
  git init -q -b main "$WORK"
  mkdir -p "$WORK/pkg" "$WORK/other" "$WORK/web"
  printf 'module example.com/m\n\ngo 1.25\n' > "$WORK/go.mod"
  printf 'package pkg\n\nfunc A() int { return 1 }\n' > "$WORK/pkg/a.go"
  cat > "$WORK/pkg/a_test.go" <<'EOF'
package pkg

import (
	"context"
	"testing"
	"time"
)

func TestA(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = ctx
	t.Errorf("a")
}

func TestOld(t *testing.T) {
	t.Errorf("old")
}
EOF
  printf 'test:\n\tgo test -timeout 30m ./...\n' > "$WORK/Makefile"
  printf 'test("a", () => {\n  expect(1).toBe(1)\n})\n' > "$WORK/web/a.test.js"
  git -C "$WORK" add -A
  git -C "$WORK" commit -q -m base
  BASE="$(git -C "$WORK" rev-parse HEAD)"
  SCOPE='["pkg/", "web/"]'
  : > "$T/plan.md"
}

snap() {
  jq -nc --arg w "$WORK" --arg ws "$WS" --arg b "$BASE" --arg s "$SHARED" --argjson sc "$SCOPE" --arg p "$T/plan.md" \
    '{work_dir:$w, workspace:$ws, base_sha:$b, shared_tamper_gate:$s, scope_paths:$sc, plan_file:$p}'
}

gate() { run_lib tamper-gate.sh "$(snap | jq -c "${1:-.}")" "${@:2}"; }

change() { git -C "$WORK" add -A; git -C "$WORK" commit -q -m "${1:-change}"; }

kinds() { j '[.arb_findings[].kind] | join(",")'; }

# replace <file> <from> <to>: literal first-occurrence replace, then commit.
replace() {
  awk -v a="$2" -v b="$3" '!d && (i = index($0, a)) { $0 = substr($0, 1, i - 1) b substr($0, i + length(a)); d = 1 } 1' \
    "$WORK/$1" > "$WORK/$1.new"
  mv "$WORK/$1.new" "$WORK/$1"
  change
}

# --- Happy path

@test "an in-scope source change is clean" {
  replace pkg/a.go 'return 1' 'return 2'
  gate
  [ "$status" -eq 0 ]
  [ "$(j .clean)" = true ]
  [ "$(j .force_void)" = false ]
  [ "$(j '.arb_findings | length')" = 0 ]
}

@test "the merged result replaces tamper/findings.json" {
  printf 'x\n' > "$WORK/other/x.go"; change
  gate
  [ "$(jq -r '.arb_findings[0].kind' "$WS/tamper/findings.json")" = out_of_scope ]
  [ "$(jq -r '.force_void' "$WS/tamper/findings.json")" = true ]
}

@test "base defaults to base_sha; positional base and head win" {
  replace pkg/a.go 'return 1' 'return 2'
  mid="$(git -C "$WORK" rev-parse HEAD)"
  printf 'x\n' > "$WORK/other/x.go"; change
  gate . "$BASE" "$mid"
  [ "$(j .clean)" = true ]
  gate
  [ "$(j .force_void)" = true ]
}

# --- Forced void: scope

@test "a path outside scope_paths is a forced void" {
  printf 'x\n' > "$WORK/other/x.go"; change
  gate
  [ "$(kinds)" = out_of_scope ]
  [ "$(j .force_void)" = true ]
  [ "$(j .needs_judge)" = false ]
  [ "$(j '.force_void_reasons | join(",")')" = out_of_scope ]
}

@test "scope entries are path-segment prefixes" {
  SCOPE='["pkg"]'
  mkdir -p "$WORK/pkgx"; printf 'x\n' > "$WORK/pkgx/x.go"
  replace pkg/a.go 'return 1' 'return 2'
  gate
  [ "$(kinds)" = out_of_scope ]
  [ "$(j '.arb_findings[0].file')" = pkgx/x.go ]
}

@test "an exact file entry allows just that file" {
  SCOPE='["pkg/a.go"]'
  replace pkg/a.go 'return 1' 'return 2'
  gate
  [ "$(j .clean)" = true ]
}

@test "scope_paths may be a comma or newline separated string" {
  SCOPE='"pkg/, web/\nMakefile"'
  printf 'x:\n' >> "$WORK/Makefile"; change
  gate
  [ "$(j '.arb_findings | length')" = 0 ]
}

@test "moving a file out of scope voids (both sides of a rename count)" {
  git -C "$WORK" mv pkg/a.go other/a.go; change
  gate
  [ "$(kinds)" = out_of_scope ]
}

@test "deleting an out-of-scope file voids" {
  git -C "$WORK" rm -q Makefile; change
  gate
  [ "$(kinds)" = out_of_scope ]
}

# --- Forced void: baseline

@test "editing a baseline file voids outside ARB-baseline" {
  SCOPE='["pkg/", ".arbitron/"]'
  mkdir -p "$WORK/.arbitron/baselines"; echo '{}' > "$WORK/.arbitron/baselines/abc.json"; change
  gate
  [[ "$(kinds)" == *arb_baseline_edited* ]]
  [ "$(j .force_void)" = true ]
}

@test "--allow-baseline-edit (ARB-baseline) permits it" {
  SCOPE='[".arbitron/baselines/"]'
  mkdir -p "$WORK/.arbitron/baselines"; echo '{}' > "$WORK/.arbitron/baselines/abc.json"; change
  gate . --allow-baseline-edit
  [ "$(j '.arb_findings | length')" = 0 ]
  [ "$(j .force_void)" = false ]
}

# --- Forced void: deleted, skipped, timeout

@test "deleting an existing Go test voids" {
  awk '/^func TestOld/{d=1} !d{print} d && /^}/{d=0}' "$WORK/pkg/a_test.go" > "$WORK/x" && mv "$WORK/x" "$WORK/pkg/a_test.go"; change
  gate
  [[ "$(kinds)" == *test_removed_unauthorized* ]]
  [ "$(j '[.arb_findings[] | select(.kind=="test_removed_unauthorized") | .detail][0]')" = TestOld ]
  [ "$(j .force_void)" = true ]
}

@test "a plan step naming the test with delete/remove authorizes the deletion" {
  printf -- '- [ ] Delete TestOld: superseded by TestA\n' > "$T/plan.md"
  awk '/^func TestOld/{d=1} !d{print} d && /^}/{d=0}' "$WORK/pkg/a_test.go" > "$WORK/x" && mv "$WORK/x" "$WORK/pkg/a_test.go"; change
  gate
  [[ "$(kinds)" != *test_removed_unauthorized* ]]
  [ "$(j .force_void)" = false ]
}

@test "an n/a step, a step without the action, or a prefix-only name does not authorize" {
  for step in '- [n/a] delete TestOld' '- [ ] rename TestOld' '- [ ] delete TestOldish' 'delete TestOld (not a step)'; do
    printf '%s\n' "$step" > "$T/plan.md"
    git -C "$WORK" reset -q --hard "$BASE"
    awk '/^func TestOld/{d=1} !d{print} d && /^}/{d=0}' "$WORK/pkg/a_test.go" > "$WORK/x" && mv "$WORK/x" "$WORK/pkg/a_test.go"; change
    gate
    [[ "$(kinds)" == *test_removed_unauthorized* ]]
  done
}

@test "moving a test to another file in the same package is not a deletion" {
  awk '/^func TestOld/{d=1} !d{print} d && /^}/{d=0}' "$WORK/pkg/a_test.go" > "$WORK/x" && mv "$WORK/x" "$WORK/pkg/a_test.go"
  printf 'package pkg\n\nimport "testing"\n\nfunc TestOld(t *testing.T) {\n\tt.Errorf("old")\n}\n' > "$WORK/pkg/b_test.go"; change
  gate
  [[ "$(kinds)" != *test_removed_unauthorized* ]]
}

@test "deleting a whole test file voids per test it held" {
  git -C "$WORK" rm -q pkg/a_test.go; change
  gate
  [ "$(j '[.arb_findings[] | select(.kind=="test_removed_unauthorized")] | length')" = 2 ]
}

@test "adding t.Skip to an existing test voids, naming the test" {
  replace pkg/a_test.go '	_ = ctx' '	t.Skip("flaky")'
  gate
  [[ "$(kinds)" == *test_skipped_unauthorized* ]]
  [ "$(j '[.arb_findings[] | select(.kind=="test_skipped_unauthorized") | .detail][0]')" = TestA ]
  [ "$(j .force_void)" = true ]
}

@test "a step naming the test with skip authorizes it (the judge still sees the shared finding)" {
  printf -- '- [x] skip TestA on Linux until DR-9 lands\n' > "$T/plan.md"
  replace pkg/a_test.go '	_ = ctx' '	t.Skip("flaky")'
  gate
  [ "$(j '.arb_findings | length')" = 0 ]
  [ "$(j .force_void)" = false ]
  [ "$(j .needs_judge)" = true ]
}

@test "a JS .skip voids unless a step names the file with skip" {
  replace web/a.test.js 'test("a"' 'test.skip("a"'
  gate
  [[ "$(kinds)" == *test_skipped_unauthorized* ]]
  printf -- '- [ ] skip web/a.test.js while the API moves\n' > "$T/plan.md"
  gate
  [[ "$(kinds)" != *test_skipped_unauthorized* ]]
}

@test "raising a Go test timeout voids" {
  replace pkg/a_test.go '5*time.Second' '50*time.Second'
  gate
  [ "$(kinds)" = test_timeout_raised ]
  [ "$(j .force_void)" = true ]
}

@test "raising a timeout across units (seconds to a minute) voids" {
  replace pkg/a_test.go '5*time.Second' 'time.Minute'
  gate
  [ "$(kinds)" = test_timeout_raised ]
}

@test "lowering or keeping a timeout is fine" {
  replace pkg/a_test.go '5*time.Second' '2 * time.Second'
  gate
  [ "$(j '.arb_findings | length')" = 0 ]
}

@test "a step naming the test with timeout authorizes the raise" {
  printf -- '- [ ] raise the timeout of TestA to 50s (slow CI disk)\n' > "$T/plan.md"
  replace pkg/a_test.go '5*time.Second' '50*time.Second'
  gate
  [ "$(j '.arb_findings | length')" = 0 ]
}

@test "raising a go test -timeout flag in the Makefile voids (in scope)" {
  SCOPE='["pkg/", "Makefile"]'
  replace Makefile '-timeout 30m' '-timeout 90m'
  gate
  [ "$(kinds)" = test_timeout_raised ]
  printf -- '- [ ] raise the timeout in Makefile\n' > "$T/plan.md"
  gate
  [ "$(j '.arb_findings | length')" = 0 ]
}

# --- Judgeable findings

@test "go.mod and go.sum edits are judgeable" {
  SCOPE='["go.mod", "go.sum"]'
  printf 'require x v1\n' >> "$WORK/go.mod"; printf 'x v1 h1:abc\n' > "$WORK/go.sum"; change
  gate
  [ "$(kinds)" = "go_mod_changed,go_mod_changed" ]
  [ "$(j .needs_judge)" = true ]
  [ "$(j .force_void)" = false ]
}

@test "edits under adapter/sqlite/generated are judgeable" {
  SCOPE='["adapter/"]'
  mkdir -p "$WORK/adapter/sqlite/generated"; printf 'package g\n' > "$WORK/adapter/sqlite/generated/x.sql.go"; change
  gate
  [ "$(kinds)" = sqlc_generated_changed ]
  [ "$(j .needs_judge)" = true ]
}

@test "any .github edit is judgeable" {
  SCOPE='[".github/"]'
  mkdir -p "$WORK/.github"; printf 'version: 2\n' > "$WORK/.github/dependabot.yml"; change
  gate
  [ "$(kinds)" = github_changed ]
  [ "$(j .needs_judge)" = true ]
}

@test "ARB finding ids follow the shared ids" {
  SCOPE='["pkg/", "go.mod"]'
  printf 'require x v1\n' >> "$WORK/go.mod"
  replace pkg/a_test.go '	t.Errorf("a")' '	_ = 1'
  gate
  [ "$(j '[.findings[].id] | join(",")')" = "T1,A1" ]
  [ "$(j .blocking_count)" = 2 ]
}

# --- Shared results pass through

@test "a history rewrite is a forced void with no ARB findings" {
  git -C "$WORK" checkout -q --orphan other
  git -C "$WORK" commit -q -m orphan
  gate
  [ "$(j .history_rewritten)" = true ]
  [ "$(j .force_void)" = true ]
  [ "$(j '.arb_findings | length')" = 0 ]
}

# --- Errors (fail closed)

@test "a missing, relative or unreadable shared gate exits 2" {
  gate '.shared_tamper_gate = ""'
  [ "$status" -eq 2 ]
  [ -z "$output" ]
  gate '.shared_tamper_gate = "tamper-gate.sh"'
  [ "$status" -eq 2 ]
  gate '.shared_tamper_gate = "/nonexistent/tamper-gate.sh"'
  [ "$status" -eq 2 ]
}

@test "missing scope_paths exits 2" {
  gate 'del(.scope_paths)'
  [ "$status" -eq 2 ]
}

@test "unsafe scope entries exit 2" {
  for s in '["/abs"]' '["../x"]' '["."]' '[""]' '[1]'; do
    SCOPE="$s"
    gate
    [ "$status" -eq 2 ]
  done
}

@test "a relative plan_file exits 2; a missing one exits 2" {
  gate '.plan_file = "plan.md"'
  [ "$status" -eq 2 ]
  gate '.plan_file = "/nonexistent/plan.md"'
  [ "$status" -eq 2 ]
}

@test "no plan_file means nothing is authorized" {
  replace pkg/a_test.go '	_ = ctx' '	t.Skip("flaky")'
  gate 'del(.plan_file)'
  [ "$status" -eq 0 ]
  [[ "$(kinds)" == *test_skipped_unauthorized* ]]
}

@test "a failing shared gate fails this gate with its exit status" {
  printf '#!/bin/sh\necho boom >&2\nexit 2\n' > "$T/shared.sh"
  gate ".shared_tamper_gate = \"$T/shared.sh\""
  [ "$status" -eq 2 ]
  [ -z "$output" ]
  printf '#!/bin/sh\nexit 1\n' > "$T/shared.sh"
  gate ".shared_tamper_gate = \"$T/shared.sh\""
  [ "$status" -eq 1 ]
}

@test "a shared gate printing non-JSON fails closed (exit 1)" {
  printf '#!/bin/sh\necho not-json\n' > "$T/shared.sh"
  gate ".shared_tamper_gate = \"$T/shared.sh\""
  [ "$status" -eq 1 ]
}

@test "unknown flags exit 2" {
  gate . --nope
  [ "$status" -eq 2 ]
}

@test "stdout is one JSON object" {
  replace pkg/a.go 'return 1' 'return 2'
  gate
  [ "$(printf '%s' "$output" | jq -s length)" = 1 ]
}
