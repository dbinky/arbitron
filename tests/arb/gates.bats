#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers

# Every gate runs against a real git fixture with stub go/npx/npm/gofmt/
# shellcheck/bats on an isolated PATH and ARB_GATE_RUNNER=host.
#
# Stub knobs (env): GO_BUILD_RC GO_VET_RC GO_TEST_RC GO_LIST_RC NPX_RC NPM_RC
# SHELLCHECK_RC BATS_RC. go test prints $T/head.json, or $T/base.json when run
# in the baseline worktree, or $T/race.json with -race. go list prints
# $T/list.txt. gofmt -l prints $T/gofmt.out.
setup() {
  arb_setup
  isolate_path
  SHARED="$(cd "$BATS_TEST_DIRNAME/../../samples/_lib" && pwd)/tamper-gate.sh"
  WORK="$T/work"
  WS="$T/ws"
  mkdir -p "$WS"
  mkrepo "$WORK"
  mkdir -p "$WORK/domain/thing" "$WORK/adapter/x" "$WORK/dashboard/src" "$WORK/adapter/dashboard/dist" \
           "$WORK/samples/s" "$WORK/adapter/sqlite/queries" "$WORK/adapter/sqlite/generated" "$WORK/adapter/sqlite/migrations"
  printf 'package thing\n\nfunc A() int { return 1 }\n' > "$WORK/domain/thing/thing.go"
  printf 'package x\n' > "$WORK/adapter/x/x.go"
  printf 'export const a = 1\n' > "$WORK/dashboard/src/a.ts"
  printf '<html>v1</html>\n' > "$WORK/adapter/dashboard/dist/index.html"
  printf '#!/bin/sh\necho hi\n' > "$WORK/samples/s/x.sh"
  printf -- '-- name: GetUser :one\nSELECT 1;\n' > "$WORK/adapter/sqlite/queries/users.sql"
  for f in users.sql.go other.sql.go models.go db.go; do printf 'package generated\n' > "$WORK/adapter/sqlite/generated/$f"; done
  git -C "$WORK" add -A
  git -C "$WORK" commit -q -m base
  BASE="$(git -C "$WORK" rev-parse HEAD)"
  SCOPE='["domain/", "adapter/", "dashboard/", "samples/", "scripts/", "cmd/", "go.mod", "go.sum"]'

  export ARB_GATE_RUNNER=host ARB_TEST_SEM="$T/sem" ARB_TEST_SEM_POLL=0.2
  unset ARB_TEST_SEM_LIMIT ARB_TEST_SEM_TIMEOUT
  export GO_BUILD_RC=0 GO_VET_RC=0 GO_TEST_RC=0 GO_LIST_RC=0 NPX_RC=0 NPM_RC=0 SHELLCHECK_RC=0 BATS_RC=0 SH_TEST_RC=0
  pass_all > "$T/base.json"
  pass_all > "$T/head.json"
  pass_all > "$T/race.json"
  : > "$T/gofmt.out"
  printf 'example.com/m/domain/thing example.com/m/domain/other\n' > "$T/list.txt"
  stub go '
case "$1" in
  build) exit "$GO_BUILD_RC" ;;
  vet) exit "$GO_VET_RC" ;;
  test)
    case " $* " in *" -race "*) cat "'"$T"'/race.json"; exit "$GO_TEST_RC" ;; esac
    case "$PWD" in *baseline-wt*) cat "'"$T"'/base.json" ;; *) cat "'"$T"'/head.json" ;; esac
    exit "$GO_TEST_RC" ;;
  list) [ "$GO_LIST_RC" = 0 ] || exit "$GO_LIST_RC"; cat "'"$T"'/list.txt" ;;
esac'
  stub gofmt 'cat "'"$T"'/gofmt.out"'
  stub npx 'exit "$NPX_RC"'
  stub npm '[ "$1 $2" = "run build" ] && { mkdir -p dist; cp -R "'"$T"'/built/." dist/; }; exit "$NPM_RC"'
  stub shellcheck 'exit "$SHELLCHECK_RC"'
  stub bats 'exit "$BATS_RC"'
  mkdir -p "$T/built"
  printf '<html>v1</html>\n' > "$T/built/index.html"
}

# ev <pkg> <test|-> <action>: one go test -json event line.
ev() {
  if [ "$2" = - ]; then jq -nc --arg p "example.com/m/$1" --arg a "$3" '{Action:$a, Package:$p}'
  else jq -nc --arg p "example.com/m/$1" --arg t "$2" --arg a "$3" '{Action:$a, Package:$p, Test:$t}'; fi
}

pass_all() {
  ev domain/thing TestA run
  ev domain/thing TestA pass
  ev domain/thing TestRoot pass
  ev domain/thing - pass
}

snap() {
  jq -nc --arg w "$WORK" --arg ws "$WS" --arg b "$BASE" --arg s "$SHARED" --argjson sc "$SCOPE" \
    '{work_dir:$w, workspace:$ws, base_sha:$b, shared_tamper_gate:$s, scope_paths:$sc}'
}

gates() { run_lib gates.sh "$(snap | jq -c "${1:-.}")" "${@:2}"; }

change() { git -C "$WORK" add -A; git -C "$WORK" commit -q -m "${1:-change}"; }

gs() { j ".gates[\"$1\"].status"; }
gd() { j ".gates[\"$1\"].detail"; }

touch_go() { printf 'package thing\n\nfunc A() int { return 2 }\n' > "$WORK/domain/thing/thing.go"; change; }

# --- Summary shape and verdict

@test "all gates pass on a clean Go change: verdict pass" {
  touch_go
  gates
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = pass ]
  [ "$(j '.failed | length')" = 0 ]
  [ "$(j '.gates | keys_unsorted | join(",")')" = "build,go-tests,race,dashboard,embedded-dist,scripts,format,layering,sqlc,secrets,tamper,wiring" ]
  [ "$(j .head_sha)" = "$(git -C "$WORK" rev-parse HEAD)" ]
  [ "$(j .base_sha)" = "$BASE" ]
}

@test "every gate status is pass, fail or skipped" {
  touch_go
  gates
  [ "$(j '[.gates[].status] | all(. == "pass" or . == "fail" or . == "skipped")')" = true ]
}

@test "the summary is also written to <workspace>/arb/gates/summary.json" {
  touch_go
  gates
  [ "$(jq -r .verdict "$WS/arb/gates/summary.json")" = pass ]
}

@test "stdout is exactly one JSON object" {
  touch_go
  gates
  [ "$(printf '%s' "$output" | jq -s length)" = 1 ]
}

# --- Build

@test "build: go build failure fails the gate and the verdict" {
  touch_go
  GO_BUILD_RC=1 gates
  [ "$(gs build)" = fail ]
  [ "$(j .verdict)" = fail ]
  [ "$(j '.failed | index("build") != null')" = true ]
}

@test "build: go vet runs on touched packages only" {
  touch_go
  gates
  [ "$(calls go | grep '^vet' )" = "vet ./domain/thing" ]
}

@test "build: go vet failure fails the gate" {
  touch_go
  GO_VET_RC=2 gates
  [ "$(gs build)" = fail ]
}

@test "build: missing go is a failure, never a pass" {
  touch_go
  rm "$T/stubs/go"
  gates
  [ "$(gs build)" = fail ]
  [[ "$(gd build)" == *"not found"* ]]
  [ "$(gs go-tests)" = fail ]
  [ "$(j .verdict)" = fail ]
}

# --- Go tests against the baseline

@test "go-tests: a missing baseline is recorded at base_sha first" {
  touch_go
  gates
  [ "$(gs go-tests)" = pass ]
  [ "$(j .baseline.recorded)" = true ]
  [ -f "$WS/arb/baselines/$BASE.json" ]
  [ "$(jq -r .sha "$WS/arb/baselines/$BASE.json")" = "$BASE" ]
  [ ! -d "$WS/arb/gates/baseline-wt" ]
}

@test "go-tests: an existing baseline in baseline_dir is used, not re-recorded" {
  touch_go
  gates
  : > "$T/stub.log"
  gates
  [ "$(j .baseline.recorded)" = false ]
  [ "$(j .baseline.source)" = baseline_dir ]
  [ "$(calls go | grep '^test' | grep -vc -- -race)" = 1 ]
}

@test "go-tests: a baseline committed in the work tree is used" {
  mkdir -p "$WORK/.arbitron/baselines"
  jq -n --arg s "$BASE" '{version:1, sha:$s, os:"linux", packages:{}, tests:{}}' > "$WORK/.arbitron/baselines/$BASE.json"
  change
  gates
  [ "$(j .baseline.source)" = work_tree ]
}

@test "go-tests: a failure also failing in the baseline is not new" {
  touch_go
  { ev domain/thing TestA fail; ev domain/thing - fail; } > "$T/base.json"
  { ev domain/thing TestA fail; ev domain/thing TestRoot pass; ev domain/thing - fail; } > "$T/head.json"
  GO_TEST_RC=1 gates
  [ "$(gs go-tests)" = pass ]
  [ "$(j '.new_failures | length')" = 0 ]
}

@test "go-tests: a new test failure fails the gate and is named" {
  touch_go
  { ev domain/thing TestA fail; ev domain/thing TestRoot pass; ev domain/thing - fail; } > "$T/head.json"
  GO_TEST_RC=1 gates
  [ "$(gs go-tests)" = fail ]
  [ "$(j '.new_failures | join(",")')" = "example.com/m/domain/thing TestA" ]
}

@test "go-tests: a package that newly fails without failing tests (build failure) is new" {
  touch_go
  { pass_all; ev adapter/x - fail; } > "$T/head.json"
  GO_TEST_RC=1 gates
  [ "$(gs go-tests)" = fail ]
  [ "$(j '.new_failures | join(",")')" = "example.com/m/adapter/x (package)" ]
}

@test "go-tests: a test that is new and fails is a new failure" {
  touch_go
  { pass_all; ev domain/thing TestNew fail; } > "$T/head.json"
  gates
  [ "$(j '.new_failures | join(",")')" = "example.com/m/domain/thing TestNew" ]
}

@test "go-tests: no parsable results is a failure" {
  touch_go
  echo 'go: cannot find main module' > "$T/head.json"
  GO_TEST_RC=1 gates '.baseline_dir = "'"$T/bl"'"'
  [ "$(gs go-tests)" = fail ]
}

@test "go-tests: named tests must pass" {
  touch_go
  gates '.named_tests = ["TestA"]'
  [ "$(gs go-tests)" = pass ]
  gates '.named_tests = ["TestMissing"]'
  [ "$(gs go-tests)" = fail ]
  [[ "$(gd go-tests)" == *TestMissing* ]]
}

@test "go-tests: a named test failing in the baseline still fails the gate" {
  touch_go
  { ev domain/thing TestA fail; ev domain/thing TestRoot pass; } > "$T/base.json"
  { ev domain/thing TestA fail; ev domain/thing TestRoot pass; } > "$T/head.json"
  gates '.named_tests = ["TestA"]'
  [ "$(gs go-tests)" = fail ]
}

@test "go-tests: a skipped named test does not count as passing" {
  touch_go
  { pass_all; ev domain/thing TestS skip; } > "$T/head.json"
  gates '.named_tests = ["TestS"]'
  [ "$(gs go-tests)" = fail ]
}

@test "go-tests: a baseline from another OS is refused" {
  mkdir -p "$WS/arb/baselines"
  jq -n --arg s "$BASE" '{version:1, sha:$s, os:"darwin", packages:{}, tests:{}}' > "$WS/arb/baselines/$BASE.json"
  touch_go
  gates
  [ "$(gs go-tests)" = fail ]
  [[ "$(gd go-tests)" == *darwin* ]]
}

@test "go-tests: a baseline for another sha or a corrupt baseline is refused" {
  mkdir -p "$WS/arb/baselines"
  echo '{"version":1,"sha":"other","os":"linux","packages":{},"tests":{}}' > "$WS/arb/baselines/$BASE.json"
  touch_go
  gates
  [ "$(gs go-tests)" = fail ]
  echo 'nope' > "$WS/arb/baselines/$BASE.json"
  gates
  [ "$(gs go-tests)" = fail ]
}

@test "go-tests: the go test timeout is configurable" {
  touch_go
  ARB_GO_TEST_TIMEOUT=7m gates
  [[ "$(calls go | grep '^test' | head -1)" == *"-timeout 7m"* ]]
}

# --- Race

@test "race: skipped at R1" {
  mkdir -p "$WORK/docs"; printf 'x\n' > "$WORK/docs/a.md"; change
  SCOPE='["docs/"]'
  gates
  [ "$(gs race)" = skipped ]
  [ "$(j .tier)" = R1 ]
}

@test "race: runs on touched packages at R2/R3 and fails on a new race failure" {
  touch_go
  { ev domain/thing TestA fail; ev domain/thing - fail; } > "$T/race.json"
  GO_TEST_RC=0 gates
  [ "$(calls go | grep -- '-race')" != "" ]
  [[ "$(calls go | grep -- '-race')" == *"./domain/thing"* ]]
  [ "$(gs race)" = fail ]
}

@test "race: a race failure already failing in the baseline is not new" {
  touch_go
  { ev domain/thing TestA fail; } > "$T/base.json"
  { ev domain/thing TestA fail; ev domain/thing TestRoot pass; } > "$T/head.json"
  { ev domain/thing TestA fail; } > "$T/race.json"
  gates
  [ "$(gs race)" = pass ]
}

@test "race: skipped when no Go package was touched" {
  printf 'export const a = 2\n' > "$WORK/dashboard/src/a.ts"; change
  gates
  [ "$(gs race)" = skipped ]
}

@test "race: an input tier never lowers the computed tier" {
  touch_go
  gates '.tier = "R1"'
  [ "$(j .tier)" = R2 ]
  [ "$(gs race)" != skipped ]
}

# --- Dashboard and embedded dist

@test "dashboard and embedded-dist are skipped when dashboard/ did not change" {
  touch_go
  gates
  [ "$(gs dashboard)" = skipped ]
  [ "$(gs embedded-dist)" = skipped ]
}

@test "dashboard: tsc and vitest run when dashboard/ changed" {
  printf 'export const a = 2\n' > "$WORK/dashboard/src/a.ts"; change
  mkdir -p "$WORK/dashboard/node_modules"
  gates
  [ "$(gs dashboard)" = pass ]
  [ "$(calls npx | tr '\n' ';')" = "tsc --noEmit;vitest run;" ]
}

@test "dashboard: missing node_modules are installed offline in the runner" {
  printf 'export const a = 2\n' > "$WORK/dashboard/src/a.ts"; change
  gates
  [ "$(calls npm | head -1)" = "ci --offline" ]
}

@test "dashboard: a failing check fails the gate" {
  printf 'export const a = 2\n' > "$WORK/dashboard/src/a.ts"; change
  NPX_RC=1 gates
  [ "$(gs dashboard)" = fail ]
}

@test "dashboard: missing npx fails, never passes" {
  printf 'export const a = 2\n' > "$WORK/dashboard/src/a.ts"; change
  mkdir -p "$WORK/dashboard/node_modules"
  rm "$T/stubs/npx"
  gates
  [ "$(gs dashboard)" = fail ]
}

@test "embedded-dist: a fresh build matching the committed dist passes" {
  printf 'export const a = 2\n' > "$WORK/dashboard/src/a.ts"; change
  mkdir -p "$WORK/dashboard/node_modules"
  gates
  [ "$(gs embedded-dist)" = pass ]
}

@test "embedded-dist: a stale committed dist fails and names the file" {
  printf 'export const a = 2\n' > "$WORK/dashboard/src/a.ts"; change
  mkdir -p "$WORK/dashboard/node_modules"
  printf '<html>v2</html>\n' > "$T/built/index.html"
  gates
  [ "$(gs embedded-dist)" = fail ]
  [[ "$(gd embedded-dist)" == *index.html* ]]
}

@test "embedded-dist: a failed build fails" {
  printf 'export const a = 2\n' > "$WORK/dashboard/src/a.ts"; change
  mkdir -p "$WORK/dashboard/node_modules"
  NPM_RC=1 gates
  [ "$(gs embedded-dist)" = fail ]
}

# --- Scripts

@test "scripts: skipped unless samples/ or scripts/ changed" {
  touch_go
  gates
  [ "$(gs scripts)" = skipped ]
}

@test "scripts: shellcheck on changed scripts plus bats" {
  printf '#!/bin/sh\necho bye\n' > "$WORK/samples/s/x.sh"
  printf '@test "x" { true; }\n' > "$WORK/samples/s/x_test.bats"; change
  gates
  [ "$(gs scripts)" = pass ]
  [ "$(calls shellcheck)" = "samples/s/x.sh" ]
  [[ "$(calls bats)" == *samples/s/x_test.bats* ]]
}

@test "scripts: a shellcheck or bats failure fails the gate" {
  printf '#!/bin/sh\necho bye\n' > "$WORK/samples/s/x.sh"; change
  SHELLCHECK_RC=1 gates
  [ "$(gs scripts)" = fail ]
  printf '@test "x" { true; }\n' > "$WORK/samples/s/x_test.bats"; change
  BATS_RC=1 gates
  [ "$(gs scripts)" = fail ]
}

@test "scripts: *_test.sh files run and can fail the gate" {
  printf 'exit 3\n' > "$WORK/samples/s/y_test.sh"; change
  gates
  [ "$(gs scripts)" = fail ]
  [[ "$(gd scripts)" == *y_test.sh* ]]
}

@test "scripts: missing shellcheck fails" {
  printf '#!/bin/sh\necho bye\n' > "$WORK/samples/s/x.sh"; change
  rm "$T/stubs/shellcheck"
  gates
  [ "$(gs scripts)" = fail ]
}

# --- Format

@test "format: gofmt -l on touched Go files; output fails the gate" {
  touch_go
  echo domain/thing/thing.go > "$T/gofmt.out"
  gates
  [ "$(gs format)" = fail ]
  [[ "$(gd format)" == *domain/thing/thing.go* ]]
  [ "$(calls gofmt)" = "-l domain/thing/thing.go" ]
}

@test "format: skipped when no Go file changed; deleted Go files are not formatted" {
  git -C "$WORK" rm -q adapter/x/x.go; change
  gates
  [ "$(gs format)" = skipped ]
}

@test "format: missing gofmt fails" {
  touch_go
  rm "$T/stubs/gofmt"
  gates
  [ "$(gs format)" = fail ]
}

# --- Layering

@test "layering: a domain package depending on adapter/ fails, naming both" {
  touch_go
  printf 'example.com/m/domain/thing fmt example.com/m/adapter/x\nexample.com/m/domain/other fmt\n' > "$T/list.txt"
  gates
  [ "$(gs layering)" = fail ]
  [[ "$(gd layering)" == *"example.com/m/domain/thing -> example.com/m/adapter/x"* ]]
}

@test "layering: cmd/ dependencies fail too; clean deps pass" {
  touch_go
  printf 'example.com/m/domain/thing example.com/m/cmd/arbitron\n' > "$T/list.txt"
  gates
  [ "$(gs layering)" = fail ]
  printf 'example.com/m/domain/thing fmt example.com/m/domain/other example.com/m/adapterkit\n' > "$T/list.txt"
  gates
  [ "$(gs layering)" = pass ]
}

@test "layering: go list failure fails" {
  touch_go
  GO_LIST_RC=1 gates
  [ "$(gs layering)" = fail ]
}

# --- sqlc tree

@test "sqlc: skipped when nothing under generated/ changed" {
  touch_go
  gates
  [ "$(gs sqlc)" = skipped ]
}

@test "sqlc: a changed query may change its own generated file plus models.go and db.go" {
  printf -- '-- name: GetUser :one\nSELECT 2;\n' > "$WORK/adapter/sqlite/queries/users.sql"
  for f in users.sql.go models.go db.go; do printf 'package generated // v2\n' > "$WORK/adapter/sqlite/generated/$f"; done
  change
  gates
  [ "$(gs sqlc)" = pass ]
}

@test "sqlc: a generated file whose query did not change fails, naming it" {
  printf -- '-- name: GetUser :one\nSELECT 2;\n' > "$WORK/adapter/sqlite/queries/users.sql"
  printf 'package generated // v2\n' > "$WORK/adapter/sqlite/generated/other.sql.go"
  change
  gates
  [ "$(gs sqlc)" = fail ]
  [[ "$(gd sqlc)" == *other.sql.go* ]]
}

@test "sqlc: models.go alone (no migration or query change) fails" {
  printf 'package generated // v2\n' > "$WORK/adapter/sqlite/generated/models.go"; change
  gates
  [ "$(gs sqlc)" = fail ]
}

@test "sqlc: a migration allows models.go and db.go" {
  printf 'CREATE TABLE t (id int);\n' > "$WORK/adapter/sqlite/migrations/0002_t.sql"
  printf 'package generated // v2\n' > "$WORK/adapter/sqlite/generated/models.go"; change
  gates
  [ "$(gs sqlc)" = pass ]
}

# --- Secrets

@test "secrets: a credential-shaped string added in the diff fails without echoing it" {
  printf 'package x\n\nconst k = "ghp_%s"\n' "$(printf 'a%.0s' $(seq 1 36))" > "$WORK/adapter/x/x.go"; change
  gates
  [ "$(gs secrets)" = fail ]
  [[ "$(gd secrets)" == *adapter/x/x.go* ]]
  [[ "$output" != *ghp_aaaa* ]]
}

@test "secrets: a key=value secret fails; an env var name or call does not" {
  printf 'api_key = "%s"\n' "Zq8v$(printf 'T3mN5pL2wR7xK9yB')" > "$WORK/adapter/x/conf.txt"; change
  gates
  [ "$(gs secrets)" = fail ]
  git -C "$WORK" reset -q --hard "$BASE"
  printf 'token = "%s"\n' ARBITRON_API_TOKEN_NAME > "$WORK/adapter/x/conf.txt"
  printf 'apiKey = %s(ctx)\n' tokenFromContextForRequest >> "$WORK/adapter/x/conf.txt"; change
  gates
  [ "$(gs secrets)" = pass ]
}

@test "secrets: private keys and cloud keys are caught" {
  printf -- '-----BEGIN RSA %s KEY-----\n' PRIVATE > "$WORK/adapter/x/k.pem"
  printf 'AKIA%s\n' ABCDEFGHIJKLMNOP > "$WORK/adapter/x/aws.txt"; change
  gates
  [ "$(gs secrets)" = fail ]
  [[ "$(gd secrets)" == *k.pem* ]]
  [[ "$(gd secrets)" == *aws.txt* ]]
}

@test "secrets: a credential in a test log fails" {
  touch_go
  { pass_all; jq -nc --arg o "token sk-ant-$(printf 'b%.0s' $(seq 1 30))" '{Action:"output", Package:"example.com/m/domain/thing", Output:$o}'; } > "$T/head.json"
  gates
  [ "$(gs secrets)" = fail ]
  [[ "$(gd secrets)" == *log* ]]
}

@test "secrets: removed lines are not scanned" {
  printf 'AKIA%s\n' ABCDEFGHIJKLMNOP > "$WORK/adapter/x/aws.txt"; change
  BASE="$(git -C "$WORK" rev-parse HEAD)"
  git -C "$WORK" rm -q adapter/x/aws.txt; change
  gates
  [ "$(gs secrets)" = pass ]
}

# --- Tamper

@test "tamper: a forced void fails the gate" {
  SCOPE='["adapter/"]'
  touch_go
  gates
  [ "$(gs tamper)" = fail ]
  [[ "$(gd tamper)" == *out_of_scope* ]]
}

@test "tamper: judgeable findings pass the gate but require the judge" {
  printf 'require x v1\n' >> "$WORK/go.mod"; change
  gates
  [ "$(gs tamper)" = pass ]
  [ "$(j .judge_required)" = true ]
}

@test "tamper: runs in a scratch workspace and never touches <workspace>/tamper" {
  mkdir -p "$WS/tamper"
  echo keep > "$WS/tamper/must-fix.md"
  touch_go
  gates
  [ "$(cat "$WS/tamper/must-fix.md")" = keep ]
  [ ! -e "$WS/tamper/findings.json" ]
}

@test "tamper: a missing shared gate fails closed" {
  touch_go
  gates 'del(.shared_tamper_gate)'
  [ "$(gs tamper)" = fail ]
  [ "$(j .verdict)" = fail ]
}

# --- Wiring

@test "wiring: skipped without a root_test" {
  touch_go
  gates
  [ "$(gs wiring)" = skipped ]
}

@test "wiring: the root test must pass" {
  touch_go
  gates '.root_test = "TestRoot"'
  [ "$(gs wiring)" = pass ]
  { ev domain/thing TestA pass; ev domain/thing TestRoot fail; } > "$T/head.json"
  gates '.root_test = "TestRoot"'
  [ "$(gs wiring)" = fail ]
  gates '.root_test = ["TestNope"]'
  [ "$(gs wiring)" = fail ]
}

# --- Counting semaphore

@test "semaphore: unlimited by default, wait 0, no slot files" {
  touch_go
  gates
  [ "$(j .semaphore.limit)" = 0 ]
  [ "$(j .semaphore.total_wait_seconds)" = 0 ]
  [ ! -e "$T/sem" ]
}

@test "semaphore: with a limit, a held slot makes the suite wait and the wait is recorded" {
  touch_go
  gates
  mkdir -p "$T/sem"
  flock "$T/sem/slot.1" sleep 3 &
  sleep 0.5
  ARB_TEST_SEM_LIMIT=1 gates '.baseline_dir = "'"$WS/arb/baselines"'"'
  wait
  [ "$(j .semaphore.limit)" = 1 ]
  [ "$(j '.semaphore.wait_seconds.go')" -ge 1 ]
  [ "$(gs go-tests)" = pass ]
}

@test "semaphore: a second slot is used when the first is busy" {
  touch_go
  gates
  mkdir -p "$T/sem"
  flock "$T/sem/slot.1" sleep 3 &
  sleep 0.5
  ARB_TEST_SEM_LIMIT=2 gates
  kill "$!" 2>/dev/null || true
  [ "$(j '.semaphore.wait_seconds.go')" = 0 ]
}

@test "semaphore: the limit may come from stdin" {
  touch_go
  gates '.test_sem_limit = 3'
  [ "$(j .semaphore.limit)" = 3 ]
}

@test "semaphore: a wait past ARB_TEST_SEM_TIMEOUT fails the suite's gate" {
  touch_go
  gates
  mkdir -p "$T/sem"
  flock "$T/sem/slot.1" sleep 5 &
  sleep 0.5
  ARB_TEST_SEM_LIMIT=1 ARB_TEST_SEM_TIMEOUT=1 gates
  kill "$!" 2>/dev/null || true
  [ "$(gs go-tests)" = fail ]
  [[ "$(gd go-tests)" == *semaphore* ]]
}

@test "semaphore: an invalid limit exits 2" {
  touch_go
  ARB_TEST_SEM_LIMIT=abc gates
  [ "$status" -eq 2 ]
}

# --- --only (unit runs of single gates)

@test "--only runs just the named gates and the verdict is partial, never pass" {
  touch_go
  gates . --only format,layering
  [ "$(gs format)" = pass ]
  [ "$(gs build)" = skipped ]
  [[ "$(gd build)" == *"not selected"* ]]
  [ "$(j .verdict)" = partial ]
  [ "$(calls go | grep -c '^test' || true)" = 0 ]
}

@test "--only with a failing gate is fail" {
  touch_go
  GO_BUILD_RC=1 gates . --only build
  [ "$(j .verdict)" = fail ]
}

@test "--only with an unknown gate exits 2" {
  gates . --only nope
  [ "$status" -eq 2 ]
}

# --- Runner

@test "runner: the default is the sibling gate container; without an image every code gate fails" {
  touch_go
  unset ARB_GATE_RUNNER
  unset ARB_GATE_IMAGE
  gates
  [ "$(gs build)" = fail ]
  [ "$(gs go-tests)" = fail ]
  [ "$(j .verdict)" = fail ]
  [ "$(j .runner)" = container ]
  [ "$(calls go)" = "" ]
}

@test "runner: a custom runner script receives root, cwd and the command" {
  touch_go
  printf '#!/bin/sh\nprintf "%%s|" "$@" >> "%s/runner.log"; echo >> "%s/runner.log"\nroot="$1"; cwd="$2"; shift 2\ncd "$cwd" && exec "$@"\n' "$T" "$T" > "$T/runner.sh"
  ARB_GATE_RUNNER="$T/runner.sh" gates . --only build
  [ "$(gs build)" = pass ]
  grep -q "^$WORK|$WORK|go|build|./...|" "$T/runner.log"
}

@test "runner: a runner path that does not exist fails the gates that run code" {
  touch_go
  ARB_GATE_RUNNER="$T/none.sh" gates . --only build,secrets
  [ "$(gs build)" = fail ]
  [ "$(gs secrets)" = pass ]
}

# --- Record-baseline mode

@test "record-baseline writes .arbitron/baselines/<HEAD>.json in the work tree by default" {
  run_lib gates.sh "$(jq -nc --arg w "$WORK" '{work_dir:$w}')" --record-baseline
  [ "$status" -eq 0 ]
  head="$(git -C "$WORK" rev-parse HEAD)"
  f="$WORK/.arbitron/baselines/$head.json"
  [ -f "$f" ]
  [ "$(j .path)" = "$f" ]
  [ "$(j .sha)" = "$head" ]
  [ "$(jq -r '.version, .os' "$f" | tr '\n' ' ')" = "1 linux " ]
  [ "$(jq -r '.tests["example.com/m/domain/thing"].TestA' "$f")" = pass ]
  [ "$(jq -r '.packages["example.com/m/domain/thing"]' "$f")" = pass ]
}

@test "record-baseline counts failures and honours baseline_dir" {
  { ev domain/thing TestA fail; ev domain/thing - fail; ev adapter/x - pass; } > "$T/head.json"
  run_lib gates.sh "$(jq -nc --arg w "$WORK" --arg d "$T/bl" '{work_dir:$w, baseline_dir:$d}')" --record-baseline
  [ "$status" -eq 0 ]
  [ "$(j '[.packages, .failed_packages, .tests, .failed_tests] | map(tostring) | join(" ")')" = "2 1 1 1" ]
  [ -f "$T/bl/$(git -C "$WORK" rev-parse HEAD).json" ]
}

@test "record-baseline refuses a dirty work tree" {
  echo dirty >> "$WORK/adapter/x/x.go"
  run_lib gates.sh "$(jq -nc --arg w "$WORK" '{work_dir:$w}')" --record-baseline
  [ "$status" -eq 2 ]
}

@test "record-baseline with no parsable results exits 1 and writes nothing" {
  echo 'no json' > "$T/head.json"
  run_lib gates.sh "$(jq -nc --arg w "$WORK" '{work_dir:$w}')" --record-baseline
  [ "$status" -eq 1 ]
  [ ! -d "$WORK/.arbitron/baselines" ] || [ -z "$(ls "$WORK/.arbitron/baselines")" ]
}

@test "record-baseline uses the semaphore" {
  mkdir -p "$T/sem"
  flock "$T/sem/slot.1" sleep 2 &
  sleep 0.5
  ARB_TEST_SEM_LIMIT=1 run_lib gates.sh "$(jq -nc --arg w "$WORK" '{work_dir:$w}')" --record-baseline
  wait
  [ "$status" -eq 0 ]
  [ "$(j .semaphore_wait_seconds)" -ge 1 ]
}

# --- Input errors

@test "missing work_dir, workspace or base_sha exits 2" {
  for k in work_dir workspace base_sha; do
    gates "del(.$k)"
    [ "$status" -eq 2 ]
    [ -z "$output" ]
  done
}

@test "a relative workspace or baseline_dir exits 2" {
  gates '.workspace = "ws"'
  [ "$status" -eq 2 ]
  gates '.baseline_dir = "bl"'
  [ "$status" -eq 2 ]
}

@test "a base_sha that is not a commit exits 2" {
  gates '.base_sha = "nope"'
  [ "$status" -eq 2 ]
}

@test "non-JSON stdin and unknown flags exit 2" {
  run_lib gates.sh 'x'
  [ "$status" -eq 2 ]
  gates . --nope
  [ "$status" -eq 2 ]
}
