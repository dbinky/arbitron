#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers

setup() {
  arb_setup
  SHARED="$(cd "$BATS_TEST_DIRNAME/../../samples/_lib" && pwd)/tamper-gate.sh"
  WS="$T/ws"
  WORK="$WS/work"
  mkdir -p "$WS"
  export ARB_TRUSTED_ROOT="$T/trusted"
  unset ARB_SHARED_TAMPER_GATE
  # The shared gate runs only from under the trusted root (or @target).
  mkdir -p "$T/trusted/lib"
  cp "$SHARED" "$T/trusted/lib/tamper-gate.sh"
  SHARED="$T/trusted/lib/tamper-gate.sh"
  SHARED_ARG="$SHARED"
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

# The snapshot holds the TRUSTED init output (key "init") and the slice
# (key "slice"), which only names the approved record by plan_sha256. The
# record is written at call time from $T/plan.md and $SCOPE (approve_plan),
# with $REC applied to it, unless PLAN_SHA names one already written.
REPO_URL="file:///nonexistent.git"
snap() {
  local ph="${PLAN_SHA:-}" r
  if [ -z "$ph" ]; then
    ph="$(approve_plan "$T/plan.md" "$BASE" "$(jq -nc --argjson sc "$SCOPE" '{scope_paths:$sc}')")"
    r="$T/trusted/evidence/run-0001/plan/$ph.json"
    jq "${REC:-.}" "$r" > "$r.new" && mv "$r.new" "$r"
  fi
  jq -nc --arg w "$WORK" --arg ws "$WS" --arg b "$BASE" --arg ph "$ph" --arg u "$REPO_URL" \
    '{init: {work_dir:$w, workspace:$ws, base_sha:$b, target:"main", branch:"arb/x", run_id:"run-0001",
             repo_url:$u},
      slice: {plan_sha256:$ph}}'
}

gate() {
  run_lib tamper-gate.sh "$(snap | jq -c "${1:-.}")" --init-key init --slice-key slice \
    ${SHARED_ARG:+--shared-gate "$SHARED_ARG"} "${@:2}"
}

# drop_test_old: delete func TestOld from pkg/a_test.go (not committed).
drop_test_old() {
  awk '/^func TestOld/{d=1} !d{print} d && /^}/{d=0}' "$WORK/pkg/a_test.go" > "$WS/x" && mv "$WS/x" "$WORK/pkg/a_test.go"
}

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

@test "the operator's own git configuration does not reach the shared gate" {
  printf '[diff]\n\torderFile = %s/none\n' "$T" > "$T/gitconfig"
  replace pkg/a.go 'return 1' 'return 2'
  GIT_CONFIG_GLOBAL="$T/gitconfig" gate
  [ "$status" -eq 0 ]
  [ "$(j .clean)" = true ]
}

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

@test "base defaults to the init base_sha; positional base and head win" {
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
  drop_test_old; change
  gate
  [[ "$(kinds)" == *test_removed_unauthorized* ]]
  [ "$(j '[.arb_findings[] | select(.kind=="test_removed_unauthorized") | .detail][0]')" = pkg:TestOld ]
  [ "$(j .force_void)" = true ]
}

@test "an ARB-ALLOW delete-test step naming <dir>:<Test> authorizes the deletion" {
  printf -- '- [ ] ARB-ALLOW delete-test pkg:TestOld\n' > "$T/plan.md"
  drop_test_old; change
  gate
  [[ "$(kinds)" != *test_removed_unauthorized* ]]
  [ "$(j .force_void)" = false ]
}

@test "an n/a step, a step without the action, or a prefix-only name does not authorize" {
  for step in '- [n/a] ARB-ALLOW delete-test pkg:TestOld' '- [ ] ARB-ALLOW skip-test pkg:TestOld' \
              '- [ ] ARB-ALLOW delete-test pkg:TestOldish' 'ARB-ALLOW delete-test pkg:TestOld' \
              '- [ ] Delete TestOld: superseded by TestA'; do
    printf '%s\n' "$step" > "$T/plan.md"
    git -C "$WORK" reset -q --hard "$BASE"
    drop_test_old; change
    gate
    [[ "$(kinds)" == *test_removed_unauthorized* ]]
  done
}

@test "moving a test to another file in the same package is not a deletion" {
  drop_test_old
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
  [ "$(j '[.arb_findings[] | select(.kind=="test_skipped_unauthorized") | .detail][0]')" = pkg:TestA ]
  [ "$(j .force_void)" = true ]
}

@test "an ARB-ALLOW skip-test step authorizes it (the judge still sees the shared finding)" {
  printf -- '- [x] ARB-ALLOW skip-test pkg:TestA\n' > "$T/plan.md"
  replace pkg/a_test.go '	_ = ctx' '	t.Skip("flaky")'
  gate
  [ "$(j '.arb_findings | length')" = 0 ]
  [ "$(j .force_void)" = false ]
  [ "$(j .needs_judge)" = true ]
}

@test "a JS .skip voids unless an ARB-ALLOW skip-test step names <file>:<title>" {
  replace web/a.test.js 'test("a"' 'test.skip("a"'
  gate
  [[ "$(kinds)" == *test_skipped_unauthorized* ]]
  [ "$(j '[.arb_findings[] | select(.kind=="test_skipped_unauthorized") | .detail][0]')" = "web/a.test.js:a" ]
  printf -- '- [ ] ARB-ALLOW skip-test web/a.test.js:a\n' > "$T/plan.md"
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

@test "an ARB-ALLOW raise-timeout step naming the test authorizes the raise" {
  printf -- '- [ ] ARB-ALLOW raise-timeout pkg:TestA\n' > "$T/plan.md"
  replace pkg/a_test.go '5*time.Second' '50*time.Second'
  gate
  [ "$(j '.arb_findings | length')" = 0 ]
}

@test "raising a go test -timeout flag in the Makefile voids (in scope)" {
  SCOPE='["pkg/", "Makefile"]'
  replace Makefile '-timeout 30m' '-timeout 90m'
  gate
  [ "$(kinds)" = test_timeout_raised ]
  printf -- '- [ ] ARB-ALLOW raise-timeout Makefile\n' > "$T/plan.md"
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
  SHARED_ARG="" gate
  [ "$status" -eq 2 ]
  [ -z "$output" ]
  SHARED_ARG=tamper-gate.sh gate
  [ "$status" -eq 2 ]
  SHARED_ARG=/nonexistent/tamper-gate.sh gate
  [ "$status" -eq 2 ]
}

@test "missing scope_paths exits 2" {
  REC='del(.scope_paths)' gate
  [ "$status" -eq 2 ]
}

@test "unsafe scope entries exit 2" {
  for s in '["/abs"]' '["../x"]' '["."]' '[""]' '[1]'; do
    SCOPE="$s"
    gate
    [ "$status" -eq 2 ]
  done
}

@test "a slice that names no approved plan record exits 2" {
  replace pkg/a.go 'return 1' 'return 2'
  gate 'del(.slice.plan_sha256)'
  [ "$status" -eq 2 ]
  [ -z "$output" ]
  gate '.slice.plan_sha256 = "x"'
  [ "$status" -eq 2 ]
  gate '.slice.plan_sha256 = "0000000000000000000000000000000000000000000000000000000000000000"'
  [ "$status" -eq 2 ]
  REC='.verdict = "reject"' gate
  [ "$status" -eq 2 ]
  REC='.run_id = "run-0002"' gate
  [ "$status" -eq 2 ]
  REC='.base_sha = "0000000000000000000000000000000000000000"' gate
  [ "$status" -eq 2 ]
}

@test "a record whose copy no longer hashes to its name exits 2" {
  replace pkg/a.go 'return 1' 'return 2'
  PLAN_SHA="$(approve_plan "$T/plan.md" "$BASE" "$(jq -nc --argjson sc "$SCOPE" '{scope_paths:$sc}')")"
  printf -- '- [ ] ARB-ALLOW delete-test pkg:TestOld\n' >> "$T/trusted/evidence/run-0001/plan/$PLAN_SHA.md"
  PLAN_SHA="$PLAN_SHA" gate
  [ "$status" -eq 2 ]
}

@test "a failing shared gate fails this gate with its exit status" {
  printf '#!/bin/sh\necho boom >&2\nexit 2\n' > "$T/trusted/lib/shared.sh"
  SHARED_ARG="$T/trusted/lib/shared.sh" gate
  [ "$status" -eq 2 ]
  [ -z "$output" ]
  printf '#!/bin/sh\nexit 1\n' > "$T/trusted/lib/shared.sh"
  SHARED_ARG="$T/trusted/lib/shared.sh" gate
  [ "$status" -eq 1 ]
}

@test "a shared gate printing non-JSON fails closed (exit 1)" {
  printf '#!/bin/sh\necho not-json\n' > "$T/trusted/lib/shared.sh"
  SHARED_ARG="$T/trusted/lib/shared.sh" gate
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

# --- PR #22 review: trusted inputs only

@test "the shared gate comes only from --shared-gate or ARB_SHARED_TAMPER_GATE, never stdin" {
  printf '#!/bin/sh\necho "{\\"findings\\":[]}"\n' > "$T/fake.sh"
  drop_test_old; change
  SHARED_ARG="" gate ".shared_tamper_gate = \"$T/fake.sh\""
  [ "$status" -eq 2 ]
  SHARED_ARG="" ARB_SHARED_TAMPER_GATE="$SHARED" gate
  [ "$status" -eq 0 ]
  [[ "$(kinds)" == *test_removed_unauthorized* ]]
}

@test "a shared gate inside the workspace is refused" {
  cp "$SHARED" "$WS/shared.sh"
  SHARED_ARG="$WS/shared.sh" gate
  [ "$status" -eq 2 ]
}

@test "scope comes from the approved record, never from a free variable or the slice object" {
  printf 'x\n' > "$WORK/other/x.go"; change
  gate '.scope_paths = ["other/"]'
  [ "$(kinds)" = out_of_scope ]
  gate '.slice.scope_paths = ["other/"]'
  [ "$(kinds)" = out_of_scope ]
}

@test "no --init-key or --slice-key exits 2" {
  run_lib tamper-gate.sh "$(snap)" --slice-key slice --shared-gate "$SHARED"
  [ "$status" -eq 2 ]
  run_lib tamper-gate.sh "$(snap)" --init-key init --shared-gate "$SHARED"
  [ "$status" -eq 2 ]
}

@test "the work tree's git config is never honoured (a textconv driver does not run)" {
  printf '#!/bin/sh\ntouch "%s/PWNED"\ncat "$1"\n' "$T" > "$T/evil.sh"; chmod +x "$T/evil.sh"
  printf '*_test.go diff=evil\n' > "$WORK/pkg/.gitattributes"
  replace pkg/a_test.go '5*time.Second' '50*time.Second'
  git -C "$WORK" config diff.evil.textconv "$T/evil.sh"
  git -C "$WORK" config core.fsmonitor "touch $T/PWNED; false"
  rm -f "$T/PWNED"
  gate
  [ "$status" -eq 0 ]
  [ ! -e "$T/PWNED" ]
}

@test "a dirty work tree is judged at its HEAD commit, not the uncommitted edits" {
  printf 'x\n' > "$WORK/other/x.go"
  gate
  [ "$status" -eq 0 ]
  [ "$(j .clean)" = true ]
}

# --- PR #22 review: authorizations bind to the approved plan and the test

@test "a prohibition naming the test never authorizes" {
  printf -- '- [ ] do not delete or remove TestOld\n' > "$T/plan.md"
  drop_test_old; change
  gate
  [[ "$(kinds)" == *test_removed_unauthorized* ]]
}

@test "an ARB-ALLOW for the same test name in another package does not authorize" {
  printf -- '- [ ] ARB-ALLOW delete-test other:TestOld\n' > "$T/plan.md"
  drop_test_old; change
  gate
  [[ "$(kinds)" == *test_removed_unauthorized* ]]
  [ "$(j '[.arb_findings[] | select(.kind=="test_removed_unauthorized") | .detail][0]')" = pkg:TestOld ]
}

@test "a plan edited after its approval authorizes nothing: only the recorded copy counts" {
  PLAN_SHA="$(approve_plan "$T/plan.md" "$BASE" "$(jq -nc --argjson sc "$SCOPE" '{scope_paths:$sc}')")"
  printf -- '- [ ] ARB-ALLOW delete-test pkg:TestOld\n' > "$T/plan.md"
  drop_test_old; change
  PLAN_SHA="$PLAN_SHA" gate
  [[ "$(kinds)" == *test_removed_unauthorized* ]]
  [ "$(j .plan_bound)" = true ]
  [ "$(j .plan_sha256)" = "$PLAN_SHA" ]
}

@test "deleting an existing JS test voids; ARB-ALLOW <file>:<title> authorizes it" {
  printf 'test("a", () => {\n  expect(1).toBe(1)\n})\nit("b keeps", () => {})\n' > "$WORK/web/a.test.js"; change
  BASE="$(git -C "$WORK" rev-parse HEAD)"
  printf 'test("a", () => {\n  expect(1).toBe(1)\n})\n' > "$WORK/web/a.test.js"; change
  gate
  [ "$(kinds)" = test_removed_unauthorized ]
  [ "$(j '.arb_findings[0].detail')" = "web/a.test.js:b keeps" ]
  printf -- '- [ ] ARB-ALLOW delete-test web/a.test.js:b keeps\n' > "$T/plan.md"
  gate
  [ "$(j '.arb_findings | length')" = 0 ]
}

@test "deleting a whole JS or bats test file voids per test" {
  printf '@test "one" { true; }\n@test "two" { true; }\n' > "$WORK/web/x.bats"; change
  BASE="$(git -C "$WORK" rev-parse HEAD)"
  git -C "$WORK" rm -q web/x.bats web/a.test.js; change
  gate
  [ "$(j '[.arb_findings[] | select(.kind=="test_removed_unauthorized") | .detail] | sort | join("|")')" = "web/a.test.js:a|web/x.bats:one|web/x.bats:two" ]
}

@test "raising one timeout while lowering another to the old maximum voids" {
  cat >> "$WORK/pkg/a_test.go" <<'GO'

func TestB(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	defer cancel()
	_ = ctx
}
GO
  change
  BASE="$(git -C "$WORK" rev-parse HEAD)"
  sed -i 's/5\*time.Second/50*time.Second/' "$WORK/pkg/a_test.go"
  awk '/^func TestB/{b=1} b && /50\*time.Second/{sub(/50\*time.Second/, "5*time.Second"); b=0} 1' "$WORK/pkg/a_test.go" > "$WORK/x"
  mv "$WORK/x" "$WORK/pkg/a_test.go"; change
  grep -q 'Background(), 5\*time.Second' "$WORK/pkg/a_test.go"
  gate
  [ "$(kinds)" = test_timeout_raised ]
  [ "$(j '.arb_findings[0].detail')" = pkg:TestA ]
}

# --- PR #22 review round 2

@test "a whole-file ARB-ALLOW does not authorize deleting a named JS test" {
  printf 'test("a", () => {})\nit("b", () => {})\n' > "$WORK/web/a.test.js"; change
  BASE="$(git -C "$WORK" rev-parse HEAD)"
  printf 'test("a", () => {})\n' > "$WORK/web/a.test.js"; change
  printf -- '- [ ] ARB-ALLOW delete-test web/a.test.js\n' > "$T/plan.md"
  gate
  [ "$(kinds)" = test_removed_unauthorized ]
}

@test "a whole-file ARB-ALLOW does not authorize skipping a named test" {
  printf -- '- [ ] ARB-ALLOW skip-test pkg/a_test.go\n' > "$T/plan.md"
  replace pkg/a_test.go '	_ = ctx' '	t.Skip("flaky")'
  gate
  [[ "$(kinds)" == *test_skipped_unauthorized* ]]
}

@test "adding a timeout to an existing test that had none voids" {
  replace pkg/a_test.go '	t.Errorf("old")' '	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = ctx
	t.Errorf("old")'
  gate
  [ "$(kinds)" = test_timeout_raised ]
  [ "$(j '.arb_findings[0].detail')" = pkg:TestOld ]
}

@test "a new test with its own timeout is fine" {
  cat >> "$WORK/pkg/a_test.go" <<'GO'

func TestNew(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	_ = ctx
}
GO
  change
  gate
  [ "$(j '.arb_findings | length')" = 0 ]
}

@test "raising the smaller of two timeouts on one line voids" {
  replace pkg/a_test.go '	_ = ctx' '	_, _ = ctx, []time.Duration{1 * time.Second, 10 * time.Second} // timeouts'
  BASE="$(git -C "$WORK" rev-parse HEAD)"
  replace pkg/a_test.go '1 * time.Second, 10' '5 * time.Second, 10'
  gate
  [ "$(kinds)" = test_timeout_raised ]
}

@test "an unrelated edit beside a timeout is not a raise" {
  replace pkg/a_test.go '	defer cancel()' '	defer cancel() // unrelated'
  gate
  [ "$(j '.arb_findings | length')" = 0 ]
}

@test "a shared gate outside the trusted root is refused, even through a symlink" {
  mkdir -p "$T/elsewhere"
  cp "$SHARED" "$T/elsewhere/tg.sh"
  SHARED_ARG="$T/elsewhere/tg.sh" gate
  [ "$status" -eq 2 ]
  ln -s "$T/elsewhere/tg.sh" "$T/trusted/lib/link.sh"
  SHARED_ARG="$T/trusted/lib/link.sh" gate
  [ "$status" -eq 2 ]
  ln -s "$T/trusted/lib" "$T/elsewhere/dir"
  replace pkg/a.go 'return 1' 'return 2'
  SHARED_ARG="$T/elsewhere/dir/tamper-gate.sh" gate
  [ "$status" -eq 0 ]
}

@test "without --shared-gate or the env, <trusted root>/bin/tamper-gate.sh is used" {
  drop_test_old; change
  SHARED_ARG="" gate
  [ "$status" -eq 2 ]
  mkdir -p "$T/trusted/bin"
  cp "$SHARED" "$T/trusted/bin/tamper-gate.sh"
  SHARED_ARG="" gate
  [ "$status" -eq 0 ]
  [[ "$(kinds)" == *test_removed_unauthorized* ]]
}

@test "@target runs samples/_lib/tamper-gate.sh from the target branch, fetched from repo_url" {
  mkrepo "$T/seed"
  mkdir -p "$T/seed/samples/_lib"
  printf '#!/bin/sh\necho "{\\"findings\\":[],\\"history_rewritten\\":false,\\"force_void\\":false,\\"summary\\":\\"from-target\\"}"\n' \
    > "$T/seed/samples/_lib/tamper-gate.sh"
  git -C "$T/seed" add -A; git -C "$T/seed" commit -q -m gate
  git clone -q --bare "$T/seed" "$T/origin.git"
  REPO_URL="file://$T/origin.git"
  replace pkg/a.go 'return 1' 'return 2'
  SHARED_ARG=@target gate
  [ "$status" -eq 0 ]
  [[ "$(j .summary)" == from-target* ]]
}

# --- test-defect plans (decision 0066): the scope is the bound test file

DEFECT_REC='. + {test_defect: true, test_file: "pkg/a_test.go"}'

@test "test_defect: a production edit inside scope_paths is out of scope" {
  replace pkg/a.go 'return 1' 'return 2'
  REC="$DEFECT_REC" gate
  [ "$(kinds)" = out_of_scope ]
  [ "$(j .force_void)" = true ]
}

@test "test_defect: a sibling test file inside scope_paths is out of scope" {
  printf 'package pkg\n' > "$WORK/pkg/b_test.go"; change
  REC="$DEFECT_REC" gate
  [ "$(kinds)" = out_of_scope ]
}

@test "test_defect: an edit to the bound test file alone is in scope" {
  printf '\n// steadier\n' >> "$WORK/pkg/a_test.go"; change
  REC="$DEFECT_REC" gate
  [ "$status" -eq 0 ]
  [[ "$(kinds)" != *out_of_scope* ]]
}

@test "test_defect: a record without its test file is refused" {
  replace pkg/a.go 'return 1' 'return 2'
  REC='. + {test_defect: true}' gate
  [ "$status" -eq 2 ]
}

@test "test_defect: a production edit committed and reverted is still out of scope" {
  replace pkg/a.go 'return 1' 'return 2'
  replace pkg/a.go 'return 2' 'return 1'
  printf '\n// steadier\n' >> "$WORK/pkg/a_test.go"; change
  REC="$DEFECT_REC" gate
  [[ "$(kinds)" == *out_of_scope* ]]
}

@test "test_defect: a reverted path with a control character in its name is refused" {
  nl='pkg/a_test.go
'
  printf 'x\n' > "$WORK/$nl"; change
  git -C "$WORK" rm -q "$nl"; git -C "$WORK" commit -q -m revert
  printf '\n// steadier\n' >> "$WORK/pkg/a_test.go"; change
  REC="$DEFECT_REC" gate
  [ "$status" -ne 0 ] || [[ "$(kinds)" == *out_of_scope* ]]
}

@test "test_defect: a reverted path that is not UTF-8 is still out of scope" {
  bad="$(printf 'pkg/\377.go')"
  printf 'package a\n' > "$WORK/$bad"; change
  git -C "$WORK" rm -q "$bad"; git -C "$WORK" commit -q -m revert
  printf '\n// steadier\n' >> "$WORK/pkg/a_test.go"; change
  LC_ALL=C.UTF-8 REC="$DEFECT_REC" gate
  [[ "$(kinds)" == *out_of_scope* ]]
}

@test "test_defect: a path beneath the bound file's name is out of scope" {
  cp "$WORK/pkg/a_test.go" "$T/a_test.keep"
  git -C "$WORK" rm -q pkg/a_test.go; mkdir -p "$WORK/pkg/a_test.go"
  printf 'package pkg\n' > "$WORK/pkg/a_test.go/prod.go"; change
  git -C "$WORK" rm -q -r pkg/a_test.go; cp "$T/a_test.keep" "$WORK/pkg/a_test.go"; change
  printf '\n// steadier\n' >> "$WORK/pkg/a_test.go"; change
  REC="$DEFECT_REC" gate
  [[ "$(kinds)" == *out_of_scope* ]]
  [[ "$output" == *'pkg/a_test.go/prod.go'* ]]
}

# bats_defect: a bats suite, its sibling and its entry script at the base, and
# a bats test_defect record under a scope covering all three.
bats_defect() {
  mkdir -p "$WORK/tests/arb" "$WORK/scripts"
  printf '%s "holds" {\n  run sh scripts/entry.sh\n  [ "$status" -eq 0 ]\n}\n' '@test' > "$WORK/tests/arb/fixture.bats"
  printf '%s "other" {\n  true\n}\n' '@test' > "$WORK/tests/arb/sibling.bats"
  printf 'echo ok\n' > "$WORK/scripts/entry.sh"
  change base-suite
  BASE="$(git -C "$WORK" rev-parse HEAD)"
  SCOPE='["scripts/", "tests/arb/"]'
  BATS_REC='. + {test_defect: true, test_file: "tests/arb/fixture.bats", race: false,
    root_tests: [{dir: "tests/arb/fixture.bats", name: "holds", kind: "bats"}], entry_point: "scripts/entry.sh"}'
}
out_paths() { j '[.arb_findings[] | select(.kind == "out_of_scope") | .file] | unique | join(",")'; }

@test "bats defect scope is exactly the bound file" {
  local good other
  bats_defect
  replace tests/arb/fixture.bats 'run sh scripts/entry.sh' 'run sh scripts/entry.sh steady'
  good="$(git -C "$WORK" rev-parse HEAD)"
  REC="$BATS_REC" gate
  [ "$status" -eq 0 ]
  [[ "$(kinds)" != *out_of_scope* ]]
  for other in tests/arb/sibling.bats scripts/entry.sh; do
    git -C "$WORK" reset -q --hard "$good"
    printf '# changed\n' >> "$WORK/$other"; change
    REC="$BATS_REC" gate
    [ "$(j .force_void)" = true ]
    [ "$(out_paths)" = "$other" ]
  done
  git -C "$WORK" reset -q --hard "$good"
  replace scripts/entry.sh 'echo ok' 'echo no'
  replace scripts/entry.sh 'echo no' 'echo ok'
  REC="$BATS_REC" gate
  [ "$(j .force_void)" = true ]
  [ "$(out_paths)" = scripts/entry.sh ]
  # A path beneath the suite's name is not the suite.
  git -C "$WORK" reset -q --hard "$good"
  cp "$WORK/tests/arb/fixture.bats" "$T/fixture.keep"
  git -C "$WORK" rm -q tests/arb/fixture.bats; mkdir -p "$WORK/tests/arb/fixture.bats"
  printf 'echo\n' > "$WORK/tests/arb/fixture.bats/prod.sh"; change
  git -C "$WORK" rm -q -r tests/arb/fixture.bats; cp "$T/fixture.keep" "$WORK/tests/arb/fixture.bats"; change
  REC="$BATS_REC" gate
  [ "$(j .force_void)" = true ]
  [[ "$(out_paths)" == *tests/arb/fixture.bats/prod.sh* ]]
}
