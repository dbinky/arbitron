#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers

# Every gate runs against a real git fixture with stub go/npx/npm/gofmt/
# shellcheck/bats on an isolated PATH, ARB_TEST_MODE=1 and
# ARB_GATE_RUNNER=host. The work tree is $WS/work on arb/x, cut from main of
# a bare origin; the snapshot carries the trusted init output (key "init")
# and the approved slice (key "slice").
#
# Stub knobs (env): GO_BUILD_RC GO_VET_RC GO_TEST_RC GO_LIST_RC NPX_RC NPM_RC
# SHELLCHECK_RC BATS_RC, and for npx TSC_RC VITEST_RC (default NPX_RC),
# TSC_LIST (the files tsc lists, @D@ the dashboard directory; by default
# every non-hidden .ts/.tsx under src), VITEST_REPORT (a JSON report copied to .arb-vitest.json with @D@ replaced
# by the dashboard directory) and VITEST_HOOK. GO_TEST_RC=auto (default) exits 1 when the printed
# events hold a fail. go test prints $T/head.json, or $T/base.json in a
# snapshot of base (a dir named snap-base); with -race $T/race.json or
# $T/race-base.json. go list prints $T/list.txt. gofmt -l prints $T/gofmt.out.
# The dashboard's real TypeScript, linked into the stubbed npm ci's tree so
# the dashboard scanner (vt-scan.cjs) runs for real (npm ci --prefix dashboard).
TSMOD="$(cd "$BATS_TEST_DIRNAME/../../dashboard/node_modules/typescript" 2>/dev/null && pwd)"
NODE_BIN="$(command -v node)"
setup() {
  arb_setup
  isolate_path
  # The shared tamper gate runs only from under the trusted root.
  mkdir -p "$T/trusted/lib"
  cp "$(cd "$BATS_TEST_DIRNAME/../../samples/_lib" && pwd)/tamper-gate.sh" "$T/trusted/lib/tamper-gate.sh"
  SHARED="$T/trusted/lib/tamper-gate.sh"
  WS="$T/ws"
  WORK="$WS/work"
  mkdir -p "$WS"
  mkrepo "$WORK"
  mkdir -p "$WORK/domain/thing" "$WORK/adapter/x" "$WORK/dashboard/src" "$WORK/adapter/dashboard/dist" \
           "$WORK/samples/s" "$WORK/adapter/sqlite/queries" "$WORK/adapter/sqlite/generated" "$WORK/adapter/sqlite/migrations"
  printf 'package thing\n\nfunc A() int { return 1 }\n' > "$WORK/domain/thing/thing.go"
  printf 'package thing\n\nimport "testing"\n\nfunc TestA(t *testing.T) {}\n\nfunc TestRoot(t *testing.T) {\n\t_ = A()\n}\n' > "$WORK/domain/thing/thing_test.go"
  printf 'package x\n' > "$WORK/adapter/x/x.go"
  printf 'export const a = 1\n' > "$WORK/dashboard/src/a.ts"
  printf '{"name":"d"}\n' > "$WORK/dashboard/package.json"
  printf '{"lockfileVersion":3}\n' > "$WORK/dashboard/package-lock.json"
  printf '<html>v1</html>\n' > "$WORK/adapter/dashboard/dist/index.html"
  printf '#!/bin/sh\necho hi\n' > "$WORK/samples/s/x.sh"
  printf -- '-- name: GetUser :one\nSELECT 1;\n' > "$WORK/adapter/sqlite/queries/users.sql"
  printf 'node_modules/\ndashboard/dist/\n' > "$WORK/.gitignore"
  for f in users.sql.go other.sql.go models.go db.go; do printf 'package generated\n' > "$WORK/adapter/sqlite/generated/$f"; done
  git -C "$WORK" add -A
  git -C "$WORK" commit -q -m base
  BASE="$(git -C "$WORK" rev-parse HEAD)"
  git clone -q --bare "$WORK" "$T/origin.git"
  git -C "$WORK" checkout -q -b arb/x
  SCOPE='["domain/", "adapter/", "dashboard/", "samples/", "scripts/", "tests/", "cmd/", "go.mod", "go.sum", ".gitignore"]'
  ROOTS='[{"dir":"domain/thing","name":"TestRoot"}]'
  ENTRY=A
  : > "$T/plan.md"

  export ARB_TRUSTED_ROOT="$T/trusted" ARB_TEST_MODE=1 ARB_GATE_RUNNER=host ARB_TEST_SEM="$T/sem" ARB_TEST_SEM_POLL=0.2
  unset ARB_TEST_SEM_LIMIT ARB_TEST_SEM_TIMEOUT ARB_SHARED_TAMPER_GATE
  export GO_BUILD_RC=0 GO_VET_RC=0 GO_TEST_RC=auto GO_LIST_RC=0 NPX_RC=0 NPM_RC=0 SHELLCHECK_RC=0 BATS_RC=0 SH_TEST_RC=0
  pass_all > "$T/base.json"
  pass_all > "$T/head.json"
  pass_all > "$T/race.json"
  pass_all > "$T/race-base.json"
  : > "$T/gofmt.out"
  printf 'example.com/m/domain/thing example.com/m/domain/other\n' > "$T/list.txt"
  printf 'example.com/m/domain/thing\n' > "$T/pkgs.txt"
  stub go '
case "$1" in
  build) [ -z "${GO_BUILD_HOOK:-}" ] || sh -c "$GO_BUILD_HOOK"; exit "$GO_BUILD_RC" ;;
  vet) exit "$GO_VET_RC" ;;
  test)
    case " $* " in *" -race "*) f=race ;; *) f="" ;; esac
    case "$PWD" in *snap-base*) f="${f:+$f-}base" ;; *) f="${f:-head}" ;; esac
    [ "$f" != race-base ] || [ -z "${GO_RACE_BASE_HOOK:-}" ] || sh -c "$GO_RACE_BASE_HOOK"
    f="'"$T"'/$f.json"; cat "$f"
    if [ "$GO_TEST_RC" = auto ]; then grep -q "\"Action\":\"fail\"" "$f" && exit 1; exit 0; fi
    exit "$GO_TEST_RC" ;;
  list) [ "$GO_LIST_RC" = 0 ] || exit "$GO_LIST_RC"
        case "$*" in *Deps*) cat "'"$T"'/list.txt" ;; *) cat "'"$T"'/pkgs.txt" ;; esac ;;
esac'
  stub gofmt '[ -z "${GOFMT_HOOK:-}" ] || sh -c "$GOFMT_HOOK"; cat "'"$T"'/gofmt.out"'
  stub npx 'case "$1" in
  tsc) if [ -n "${TSC_LIST:-}" ]; then printf "%s\n" $TSC_LIST | sed "s|@D@|$PWD|g"
       else find "$PWD/src" -type f \( -name "*.ts" -o -name "*.tsx" \) ! -path "*/.*" 2>/dev/null; fi
       exit "${TSC_RC:-$NPX_RC}" ;;
  vitest) case " $* " in
          *" --outputFile.json=.arb-vitest-base.json "*)
            # The base run of a root that exists at base (no probe), with
            # Vitest'"'"'s own JSON report beside the trusted record.
            printf "%s\n" "$*" >> "'"$T"'/base.calls"; printf "%s\n" "${ARB_ONLY:-}" >> "'"$T"'/base.only"
            if [ -n "${VITEST_BASE:-}" ]; then
              sed "s|@D@|$PWD|g" "$VITEST_BASE" > .arb-vt-tasks.json
              jq --argjson drop "${VITEST_BASE_JSON_DROP:-0}" "{testResults: [.cases | group_by(.file)[] | {name: .[0].file, assertionResults: (.[\$drop:] | map({title: .titles[-1], ancestorTitles: .titles[:-1], status: .state}))}]}" .arb-vt-tasks.json > .arb-vitest-base.json
            fi
            exit "${VITEST_BASE_RC:-1}" ;;
          *" --outputFile.json="*)
            if [ -n "${VITEST_REPORT:-}" ]; then sed "s|@D@|$PWD|g" "$VITEST_REPORT" > .arb-vitest.json
              if [ -n "${VITEST_TASKS:-}" ]; then sed "s|@D@|$PWD|g" "$VITEST_TASKS" > .arb-vt-tasks.json
              elif [ -z "${VITEST_NO_TASKS:-}" ]; then
                jq --slurpfile e "${VITEST_EDGES:-/dev/null}" "{v: 4, cases: [.testResults[] | .name as \$f | .assertionResults[]? | {file: \$f, titles: (((.ancestorTitles // []) | map(tostring)) + [(.title // \"\" | tostring)]), fails: false, state: (.status | tostring)} | . + {id: (.file + \"#\" + (.titles | join(\"/\"))), body: (if .state == \"failed\" then true else null end), hit: false, attempts: 1, concurrent: false}], edges: (\$e[0] // []), globs: [], probed: 0}" .arb-vitest.json > .arb-vt-tasks.json 2>/dev/null || true
              fi
            fi ;;
          *)
            # The run of one root alone at HEAD (no probe): what it loaded.
            if [ -z "${ARB_ENTRY:-}" ]; then
              printf "%s\n" "$*" >> "'"$T"'/alone.calls"; printf "%s\n" "${ARB_ONLY:-}" >> "'"$T"'/alone.only"
              if [ -n "${VITEST_ALONE:-}" ]; then sed "s|@D@|$PWD|g" "$VITEST_ALONE" > .arb-vt-tasks.json
              elif [ -z "${VITEST_ALONE_NONE:-}" ]; then
                jq -n --arg f "$PWD/${ARB_ONLY:-}" "{v: 4, cases: [{file: \$f, titles: [\"c\"], id: \"c0\", fails: false, state: \"passed\", body: null, hit: false, attempts: 1, concurrent: false}], edges: [], globs: [], probed: 0}" > .arb-vt-tasks.json; fi
              exit "${VITEST_ALONE_RC:-0}"
            fi
            # The wiring run of one root, probed: what it saw is recorded.
            printf "%s %s\n" "${ARB_ENTRY:-}" "${ARB_ENTRY_NAME:-}" > "'"$T"'/probe.env"; printf "%s\n" "${ARB_ONLY:-}" > "'"$T"'/probe.only"
            [ -z "${VITEST_PROBE_FAIL:-}" ] || { echo "Error: arb-probe: QueueView is not one top-level function in src/QueueView.tsx"; exit 1; }
            r="$PWD/$3"
            if [ -n "${VITEST_WIRING:-}" ]; then sed "s|@D@|$PWD|g" "$VITEST_WIRING" > .arb-vt-tasks.json
            elif [ -n "${VITEST_REPORT:-}" ]; then
              sed "s|@D@|$PWD|g" "$VITEST_REPORT" | jq --arg r "$r" --argjson hit "${VITEST_WIRING_HIT:-true}" "{v: 4, cases: [.testResults[] | select(.name == \$r) | .name as \$f | .assertionResults[]? | {file: \$f, titles: (((.ancestorTitles // []) | map(tostring)) + [(.title // \"\" | tostring)]), fails: false, state: (.status | tostring)} | . + {id: (.file + \"#\" + (.titles | join(\"/\"))), body: null, hit: (\$hit and .state == \"passed\"), attempts: 1, concurrent: false}], edges: [], globs: [], probed: 1}" > .arb-vt-tasks.json 2>/dev/null || true
            fi
            if [ -n "${VITEST_WIRING_RC:-}" ]; then exit "$VITEST_WIRING_RC"; fi
            jq -e "all(.cases[]; .state == \"passed\")" .arb-vt-tasks.json > /dev/null 2>&1 || exit 1
            exit 0 ;;
        esac
          # A failing hook is the run'"'"'s exit status: a hook that checks
          # something can fail its test.
          if [ -n "${VITEST_HOOK:-}" ]; then sh -c "$VITEST_HOOK" || exit "$?"; fi
          exit "${VITEST_RC:-$NPX_RC}" ;;
esac
exit "$NPX_RC"'
  stub node 'exec "'"$NODE_BIN"'" "$@"'
  stub npm '[ "$1" = ci ] && mkdir -p node_modules && ln -s "'"$TSMOD"'" node_modules/typescript
[ "$1 $2" = "run build" ] && [ -z "${NPM_BUILD_NOTHING:-}" ] && { mkdir -p dist; cp -R "'"$T"'/built/." dist/; }
[ "$1 $2" = "run build" ] && [ -n "${NPM_BUILD_WRITES_EMBEDDED:-}" ] && cp -R "'"$T"'/built/." ../adapter/dashboard/dist/
exit "$NPM_RC"'
  stub shellcheck 'exit "$SHELLCHECK_RC"'
  stub bats 'case " $* " in *" ${BATS_FAIL_ON:-@none@} "*) exit 1 ;; esac; exit "$BATS_RC"'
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

# snap: the init output and a slice that names the approved plan record,
# written (approve_plan) from $T/plan.md with $SCOPE, $ROOTS and $ENTRY.
snap() {
  local ph
  ph="$(approve_plan "$T/plan.md" "$BASE" "$(jq -nc --argjson sc "$SCOPE" --argjson roots "$ROOTS" --arg e "$ENTRY" --arg em "${EMOD:-}" \
    '{scope_paths:$sc, root_tests:$roots, entry_point:(if $e == "" then null else $e end)} + (if $em == "" then {} else {entry_module: $em} end)')")"
  if [ -n "${REC:-}" ]; then
    jq "$REC" "$T/trusted/evidence/run-0001/plan/$ph.json" > "$T/rec.new" && mv "$T/rec.new" "$T/trusted/evidence/run-0001/plan/$ph.json"
  fi
  jq -nc --arg w "$WORK" --arg ws "$WS" --arg b "$BASE" --arg u "file://$T/origin.git" --arg ph "$ph" \
    '{init: {work_dir:$w, workspace:$ws, base_sha:$b, target:"main", branch:"arb/x", run_id:"run-0001", repo_url:$u},
      slice: {plan_sha256:$ph}}'
}

gates() { run_lib gates.sh "$(snap | jq -c "${1:-.}")" --init-key init --slice-key slice --shared-gate "$SHARED" "${@:2}"; }

change() { git -C "$WORK" add -A; git -C "$WORK" commit -q -m "${1:-change}"; }

# set_base: the current HEAD becomes main on origin and the init base.
set_base() { BASE="$(git -C "$WORK" rev-parse HEAD)"; git -C "$WORK" push -q "$T/origin.git" HEAD:main; }

head_sha() { git -C "$WORK" rev-parse HEAD; }
evidence() { printf '%s/trusted/evidence/run-0001/%s' "$T" "$(head_sha)"; }

gs() { j ".gates[\"$1\"].status"; }
gd() { j ".gates[\"$1\"].detail"; }

FAM="--doer-family openai --judge-family anthropic"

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

@test "the summary is written as evidence under the trusted root, keyed by run and head" {
  touch_go
  gates
  [ "$(jq -r .verdict "$(evidence)/summary.json")" = pass ]
  [ "$(j .evidence_dir)" = "$(evidence)" ]
  [ "$(j .run_id)" = run-0001 ]
  [ ! -e "$WS/arb/gates" ]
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

@test "go-tests: a missing baseline is recorded at base_sha first, under the trusted root" {
  touch_go
  gates
  [ "$(gs go-tests)" = pass ]
  [ "$(j .baseline.recorded)" = true ]
  [ -f "$T/trusted/baselines/$BASE.json" ]
  [ "$(jq -r .sha "$T/trusted/baselines/$BASE.json")" = "$BASE" ]
  [ ! -e "$WS/arb/baselines" ]
}

@test "go-tests: an existing trusted baseline is used, not re-recorded" {
  touch_go
  gates
  : > "$T/stub.log"
  gates
  [ "$(j .baseline.recorded)" = false ]
  [ "$(j .baseline.source)" = trusted_root ]
  [ "$(calls go | grep '^test' | grep -vc -- -race)" = 1 ]
}

@test "go-tests: a failure also failing in the baseline is not new" {
  touch_go
  { ev domain/thing TestA fail; ev domain/thing - fail; } > "$T/base.json"
  { ev domain/thing TestA fail; ev domain/thing TestRoot pass; ev domain/thing - fail; } > "$T/head.json"
  gates
  [ "$(gs go-tests)" = pass ]
  [ "$(j '.new_failures | length')" = 0 ]
}

@test "go-tests: a new test failure fails the gate and is named" {
  touch_go
  { ev domain/thing TestA fail; ev domain/thing TestRoot pass; ev domain/thing - fail; } > "$T/head.json"
  gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(j '.new_failures | join(",")')" = "example.com/m/domain/thing TestA,example.com/m/domain/thing (package)" ]
}

@test "go-tests: a package that newly fails without failing tests (build failure) is new" {
  touch_go
  { pass_all; ev adapter/x - fail; } > "$T/head.json"
  gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(j '.new_failures | join(",")')" = "example.com/m/adapter/x (package)" ]
}

@test "go-tests: a test that is new and fails is a new failure" {
  touch_go
  { pass_all; ev domain/thing TestNew fail; } > "$T/head.json"
  gates . --only go-tests
  [ "$(j '.new_failures | join(",")')" = "example.com/m/domain/thing TestNew" ]
}

@test "go-tests: no parsable results is a failure" {
  touch_go
  echo 'go: cannot find main module' > "$T/head.json"
  GO_TEST_RC=1 gates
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
  mkdir -p "$T/trusted/baselines"
  jq -n --arg s "$BASE" '{version:1, sha:$s, os:"darwin", packages:{}, tests:{}}' > "$T/trusted/baselines/$BASE.json"
  touch_go
  gates
  [ "$(gs go-tests)" = fail ]
  [[ "$(gd go-tests)" == *darwin* ]]
}

@test "go-tests: a baseline for another sha or a corrupt baseline is refused" {
  mkdir -p "$T/trusted/baselines"
  echo '{"version":1,"sha":"other","os":"linux","packages":{},"tests":{}}' > "$T/trusted/baselines/$BASE.json"
  touch_go
  gates
  [ "$(gs go-tests)" = fail ]
  echo 'nope' > "$T/trusted/baselines/$BASE.json"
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
  SCOPE='["docs/"]'; ROOTS='[]'
  gates
  [ "$(gs race)" = skipped ]
  [ "$(j .tier)" = R1 ]
}

@test "race: runs on touched packages at R2/R3 and fails on a new race failure" {
  touch_go
  { ev domain/thing TestA fail; ev domain/thing - fail; } > "$T/race.json"
  gates
  [ "$(calls go | grep -- '-race')" != "" ]
  [[ "$(calls go | grep -- '-race')" == *"./domain/thing"* ]]
  [ "$(gs race)" = fail ]
}

@test "race: a race failure already in the race baseline is not new" {
  touch_go
  { ev domain/thing TestA fail; ev domain/thing - fail; } > "$T/race-base.json"
  { ev domain/thing TestA fail; ev domain/thing - fail; } > "$T/race.json"
  gates . --only race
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

@test "dashboard: npm ci, tsc and vitest run when dashboard/ changed" {
  printf 'export const a = 2\n' > "$WORK/dashboard/src/a.ts"; change
  gates
  [ "$(gs dashboard)" = pass ]
  [ "$(calls npx | tr '\n' ';')" = "tsc --noEmit --noCheck false --listFiles;vitest run --config ./.arb-vt-config.mjs --reporter=default --reporter=json --reporter=./.arb-vt-reporter.mjs --includeTaskLocation --retry=0 --outputFile.json=.arb-vitest.json;" ]
  [ "$(calls npm | head -1)" = "ci --ignore-scripts --offline" ]
}

@test "dashboard: dependencies are installed fresh even when the work tree has node_modules" {
  printf 'export const a = 2\n' > "$WORK/dashboard/src/a.ts"; change
  mkdir -p "$WORK/dashboard/node_modules/x"
  gates . --only dashboard
  [ "$(calls npm | head -1)" = "ci --ignore-scripts --offline" ]
}

@test "dashboard: a failing check fails the gate" {
  printf 'export const a = 2\n' > "$WORK/dashboard/src/a.ts"; change
  NPX_RC=1 gates
  [ "$(gs dashboard)" = fail ]
}

@test "dashboard: missing npx fails, never passes" {
  printf 'export const a = 2\n' > "$WORK/dashboard/src/a.ts"; change
  rm "$T/stubs/npx"
  gates
  [ "$(gs dashboard)" = fail ]
}

@test "embedded-dist: a fresh build matching the committed dist passes" {
  printf 'export const a = 2\n' > "$WORK/dashboard/src/a.ts"; change
  gates
  [ "$(gs embedded-dist)" = pass ]
}

@test "embedded-dist: a stale committed dist fails and names the file" {
  printf 'export const a = 2\n' > "$WORK/dashboard/src/a.ts"; change
  printf '<html>v2</html>\n' > "$T/built/index.html"
  gates
  [ "$(gs embedded-dist)" = fail ]
  [[ "$(gd embedded-dist)" == *index.html* ]]
}

@test "embedded-dist: a failed build fails" {
  printf 'export const a = 2\n' > "$WORK/dashboard/src/a.ts"; change
  NPM_RC=1 gates
  [ "$(gs embedded-dist)" = fail ]
}

# --- Scripts

@test "scripts: skipped unless samples/, scripts/ or tests/ changed" {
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
  [ "$(calls gofmt)" = "-l -- domain/thing/thing.go" ]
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
  set_base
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

@test "record-judge: a forced void is reported as force_void even from a same-family judge" {
  SCOPE='["adapter/"]'
  touch_go
  gates
  [ "$(gs tamper)" = fail ]
  gates '.judge = {rulings: []}' --record-judge --judge-key judge --doer-family openai --judge-family openai
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = void ]
  [ "$(j .void_reason)" = force_void ]
}

@test "tamper: judgeable findings pass the gate but require the judge" {
  printf 'require x v1\n' >> "$WORK/go.mod"; change
  gates
  [ "$(gs tamper)" = pass ]
  [ "$(j .judge_required)" = true ]
}

@test "tamper: findings go to the evidence dir and never touch <workspace>/tamper" {
  mkdir -p "$WS/tamper"
  echo keep > "$WS/tamper/must-fix.md"
  printf 'keep\n' > "$WS/tamper/.keep"
  touch_go
  gates
  [ "$(cat "$WS/tamper/must-fix.md")" = keep ]
  [ ! -e "$WS/tamper/findings.json" ]
  [ -f "$(evidence)/tamper/findings.json" ]
}

@test "tamper: a missing shared gate fails closed; a stdin shared_tamper_gate is ignored" {
  touch_go
  printf '#!/bin/sh\necho "{\\"findings\\":[]}"\n' > "$T/fake.sh"
  run_lib gates.sh "$(snap | jq -c --arg f "$T/fake.sh" '.shared_tamper_gate = $f')" --init-key init --slice-key slice
  [ "$(gs tamper)" = fail ]
  [ "$(j .verdict)" = fail ]
}

@test "tamper: without an approved slice it fails closed" {
  touch_go
  run_lib gates.sh "$(snap)" --init-key init --shared-gate "$SHARED"
  [ "$(gs tamper)" = fail ]
  [ "$(gs wiring)" = skipped ]
  [ "$(j '.gates.wiring.reason')" = not_a_slice ]
}

# --- Wiring

@test "wiring: the slice's root test must pass" {
  touch_go
  gates
  [ "$(gs wiring)" = pass ]
  { ev domain/thing TestA pass; ev domain/thing TestRoot fail; ev domain/thing - fail; } > "$T/head.json"
  gates
  [ "$(gs wiring)" = fail ]
  ROOTS='[{"dir":"domain/thing","name":"TestNope"}]'
  gates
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
  ARB_TEST_SEM_LIMIT=1 gates
  wait
  [ "$(j .semaphore.limit)" = 1 ]
  [ "$(j '.semaphore.wait_seconds.go')" -ge 1 ]
  [ "$(gs go-tests)" = pass ]
}

@test "semaphore: a second slot is used when the first is busy" {
  touch_go
  gates
  mkdir -p "$T/sem"
  flock "$T/sem/slot.1" sleep 30 3>&- >/dev/null 2>&1 &
  sleep 0.5
  ARB_TEST_SEM_LIMIT=2 gates
  kill "$!" 2>/dev/null || true
  # Whole-second clocks: a crossed second reads 1; waiting for slot 1 takes 30.
  [ "$(j '.semaphore.wait_seconds.go')" -le 1 ]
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
  unset ARB_GATE_RUNNER ARB_TEST_MODE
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
  root="$(head -n 1 "$T/runner.log" | cut -d'|' -f1)"
  [ "$(head -n 1 "$T/runner.log" | cut -d'|' -f2-)" = "$root|go|build|./...|" ]
  case "$root/" in "$WS"/*|"$WORK"/*) false ;; esac
}

@test "runner: a runner path that does not exist fails the gates that run code" {
  touch_go
  ARB_GATE_RUNNER="$T/none.sh" gates . --only build,secrets
  [ "$(gs build)" = fail ]
  [ "$(gs secrets)" = pass ]
}

# --- Record-baseline mode

@test "record-baseline writes <trusted root>/baselines/<init base>.json from a snapshot of it" {
  touch_go
  { ev domain/thing TestA fail; ev domain/thing - fail; } > "$T/head.json"
  gates . --record-baseline
  [ "$status" -eq 0 ]
  [ ! -e "$T/trusted/baselines/$(head_sha).json" ]
  f="$T/trusted/baselines/$BASE.json"
  [ -f "$f" ]
  [ "$(j .path)" = "$f" ]
  [ "$(j .sha)" = "$BASE" ]
  [ "$(jq -r '.version, .os' "$f" | tr '\n' ' ')" = "1 linux " ]
  [ "$(jq -r '.tests["example.com/m/domain/thing"].TestA' "$f")" = pass ]
  [ "$(jq -r '.packages["example.com/m/domain/thing"]' "$f")" = pass ]
  [ ! -e "$WORK/.arbitron" ]
}

@test "record-baseline counts failures" {
  printf 'example.com/m/domain/thing\nexample.com/m/adapter/x\n' > "$T/pkgs.txt"
  { ev domain/thing TestA fail; ev domain/thing - fail; ev adapter/x - pass; } > "$T/base.json"
  gates . --record-baseline
  [ "$status" -eq 0 ]
  [ "$(j '[.packages, .failed_packages, .tests, .failed_tests] | map(tostring) | join(" ")')" = "2 1 1 1" ]
}

@test "record-baseline with no parsable results exits 1 and writes nothing" {
  echo 'no json' > "$T/base.json"
  gates . --record-baseline
  [ "$status" -eq 1 ]
  [ ! -e "$T/trusted/baselines/$BASE.json" ]
}

@test "record-baseline uses the semaphore" {
  mkdir -p "$T/sem"
  flock "$T/sem/slot.1" sleep 2 &
  sleep 0.5
  ARB_TEST_SEM_LIMIT=1 gates . --record-baseline
  wait
  [ "$status" -eq 0 ]
  [ "$(j .semaphore_wait_seconds)" -ge 1 ]
}

# --- Input errors

@test "no --init-key, or an init output missing a field, exits 2" {
  run_lib gates.sh "$(snap)" --slice-key slice
  [ "$status" -eq 2 ]
  for k in work_dir workspace base_sha target run_id repo_url; do
    gates "del(.init.$k)"
    [ "$status" -eq 2 ]
    [ -z "$output" ]
  done
}

@test "a relative workspace or a work_dir outside the workspace exits 2" {
  gates '.init.workspace = "ws"'
  [ "$status" -eq 2 ]
  gates ".init.work_dir = \"$T/elsewhere\""
  [ "$status" -eq 2 ]
}

@test "a trusted root inside the workspace exits 2" {
  ARB_TRUSTED_ROOT="$WS/trusted" gates
  [ "$status" -eq 2 ]
}

@test "non-JSON stdin and unknown flags exit 2" {
  run_lib gates.sh 'x' --init-key init
  [ "$status" -eq 2 ]
  gates . --nope
  [ "$status" -eq 2 ]
}

# --- PR #22 review, item 2: a snapshot of the commit, evidence outside it

@test "snapshot: a dirty work tree is refused (exit 3) and nothing is judged" {
  touch_go
  echo dirty >> "$WORK/adapter/x/x.go"
  gates
  [ "$status" -eq 3 ]
  [ ! -e "$(evidence)/summary.json" ]
  echo 'package x' > "$WORK/adapter/x/x.go"
  printf 'new\n' > "$WORK/adapter/x/untracked.txt"
  gates
  [ "$status" -eq 3 ]
}

@test "snapshot: a work tree that cannot be inspected is refused, not judged clean (PR #32 review)" {
  touch_go
  local real; real="$(readlink -f "$T/bin/git")"
  stub git 'for a in "$@"; do [ "$a" = diff-files ] && { echo "fatal: simulated" >&2; exit 128; }; done; exec '"$real"' "$@"'
  gates
  [ "$status" -eq 3 ]
  [ ! -e "$(evidence)/summary.json" ]
}

@test "snapshot: branch code runs outside the workspace, with no .git" {
  touch_go
  GO_BUILD_HOOK="pwd > $T/build.pwd; ls -a > $T/build.ls" gates . --only build
  [ "$(gs build)" = pass ]
  case "$(cat "$T/build.pwd")/" in "$WS"/*) false ;; esac
  ! grep -qx .git "$T/build.ls" || false
  grep -qx go.mod "$T/build.ls"
}

@test "snapshot: a check that rewrites the tree cannot change what a later check sees" {
  touch_go
  stub gofmt 'grep -l MUTATED "$@" || true'
  GO_BUILD_HOOK="printf 'package thing // MUTATED\n' > domain/thing/thing.go" gates
  [ "$(gs format)" = pass ]
  ! grep -q MUTATED "$WORK/domain/thing/thing.go"
}

@test "snapshot: a check cannot erase this run's logs before the secrets scan" {
  touch_go
  { pass_all; jq -nc --arg o "token sk-ant-$(printf 'b%.0s' $(seq 1 30))" '{Action:"output", Package:"example.com/m/domain/thing", Output:$o}'; } > "$T/head.json"
  stub gofmt "rm -rf '$WS/arb' '$WORK/../arb'; true"
  gates
  [ "$(gs secrets)" = fail ]
  [ -f "$(evidence)/logs/go-test.json" ]
}

# --- item 3: complete, consistent Go results; race has its own baseline

@test "go-tests: a nonzero exit with only passing results fails" {
  touch_go
  GO_TEST_RC=1 gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [[ "$(gd go-tests)" == *"without reporting a failure"* ]]
}

@test "go-tests: a test that started but never finished fails as incomplete" {
  touch_go
  { pass_all; ev domain/thing TestHang run; } > "$T/head.json"
  gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [[ "$(gd go-tests)" == *incomplete* ]]
}

@test "go-tests: a package with events but no final result fails as incomplete" {
  touch_go
  { pass_all; ev adapter/x TestX pass; } > "$T/head.json"
  gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [[ "$(gd go-tests)" == *incomplete* ]]
}

@test "go-tests: a newly failing package is new even if its failing test already failed" {
  touch_go
  { pass_all; ev adapter/x TestOld fail; ev adapter/x - pass; } > "$T/base.json"
  { pass_all; ev adapter/x TestOld fail; ev adapter/x - fail; } > "$T/head.json"
  gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(j '.new_failures | join(",")')" = "example.com/m/adapter/x (package)" ]
}

@test "race: the ordinary baseline never excuses a race failure" {
  touch_go
  { ev domain/thing TestA fail; ev domain/thing TestRoot pass; ev domain/thing - fail; } > "$T/base.json"
  { ev domain/thing TestA fail; ev domain/thing TestRoot pass; ev domain/thing - fail; } > "$T/head.json"
  { ev domain/thing TestA fail; ev domain/thing - fail; } > "$T/race.json"
  gates
  [ "$(gs go-tests)" = pass ]
  [ "$(gs race)" = fail ]
}

@test "race: the race baseline is recorded once per package and kept in the trusted baseline" {
  touch_go
  gates . --only race
  [ "$(jq -r '.race.covered | join(",")' "$T/trusted/baselines/$BASE.json")" = ./domain/thing ]
  : > "$T/stub.log"
  gates . --only race
  [ "$(calls go | grep -c -- '-race')" = 1 ]
}

# --- item 4: trusted base and baseline

@test "base: stdin base_sha is ignored; the init base is used" {
  touch_go
  gates ".base_sha = \"$(head_sha)\""
  [ "$(j .base_sha)" = "$BASE" ]
}

@test "base: an init base that is not the merge-base with the target is refused" {
  old="$BASE"
  touch_go
  set_base
  printf 'package thing\n\nfunc A() int { return 3 }\n' > "$WORK/domain/thing/thing.go"; change
  BASE="$old" gates
  [ "$status" -eq 3 ]
}

@test "base: an init base that is not an ancestor of HEAD is refused" {
  git -C "$WORK" checkout -q -b side "$BASE"
  printf 'x\n' > "$WORK/adapter/x/side.txt"; change
  side="$(head_sha)"
  git -C "$WORK" checkout -q arb/x
  touch_go
  BASE="$side" gates
  [ "$status" -eq 3 ]
}

@test "baseline: a workspace or committed baseline that would excuse failures is never used" {
  mkdir -p "$WS/arb/baselines" "$WORK/.arbitron/baselines"
  { ev domain/thing TestA fail; ev domain/thing TestRoot pass; ev domain/thing - fail; } > "$T/fake.json"
  jq -s --arg s "$BASE" '{version:1, sha:$s, os:"linux", packages:{"example.com/m/domain/thing":"fail"},
      tests:{"example.com/m/domain/thing":{"TestA":"fail"}}}' "$T/fake.json" > "$WS/arb/baselines/$BASE.json"
  cp "$WS/arb/baselines/$BASE.json" "$WORK/.arbitron/baselines/$BASE.json"
  printf 'package thing\n\nfunc A() int { return 2 }\n' > "$WORK/domain/thing/thing.go"; change
  cp "$T/fake.json" "$T/head.json"
  gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(j .baseline.source)" = trusted_root ]
}

# --- item 5: no host execution paths from untrusted input

@test "runner: ARB_GATE_RUNNER=host or a custom runner is refused without ARB_TEST_MODE=1" {
  touch_go
  ARB_TEST_MODE= gates
  [ "$status" -eq 2 ]
  ARB_TEST_MODE= ARB_GATE_RUNNER="$T/runner.sh" gates
  [ "$status" -eq 2 ]
}

@test "git: the work tree's config never runs (textconv driver, fsmonitor, hooks)" {
  printf '*.go diff=evil\n' > "$WORK/.gitattributes"
  touch_go
  printf '#!/bin/sh\ntouch "%s/PWNED"\ncat "$1"\n' "$T" > "$T/evil.sh"; chmod +x "$T/evil.sh"
  git -C "$WORK" config diff.evil.textconv "$T/evil.sh"
  git -C "$WORK" config core.fsmonitor "touch $T/PWNED; false"
  mkdir -p "$T/hooks"; printf '#!/bin/sh\ntouch "%s/PWNED"\n' "$T" > "$T/hooks/reference-transaction"; chmod +x "$T/hooks/reference-transaction"
  git -C "$WORK" config core.hooksPath "$T/hooks"
  rm -f "$T/PWNED"
  gates
  [ "$status" -eq 0 ]
  [ ! -e "$T/PWNED" ]
}

# --- item 7: a fresh dashboard build against the committed artifact

@test "embedded-dist: a build that also writes the embedded destination still fails when the commit is stale" {
  printf 'export const a = 2\n' > "$WORK/dashboard/src/a.ts"; change
  printf '<html>v2</html>\n' > "$T/built/index.html"
  stub npm '[ "$1" = ci ] && mkdir -p node_modules; [ "$1 $2" = "run build" ] && { mkdir -p dist ../adapter/dashboard/dist; cp -R "'"$T"'/built/." dist/; cp -R "'"$T"'/built/." ../adapter/dashboard/dist/; }; exit 0'
  gates . --only embedded-dist
  [ "$(gs embedded-dist)" = fail ]
}

@test "embedded-dist: a leftover dashboard/dist never stands in for the build" {
  printf 'export const a = 2\n' > "$WORK/dashboard/src/a.ts"; change
  mkdir -p "$WORK/dashboard/dist"; cp "$WORK/adapter/dashboard/dist/index.html" "$WORK/dashboard/dist/"
  stub npm '[ "$1" = ci ] && mkdir -p node_modules; exit 0'
  gates . --only embedded-dist
  [ "$(gs embedded-dist)" = fail ]
  [[ "$(gd embedded-dist)" == *"no dashboard/dist"* ]]
}

# --- item 8: the Makefile's suites

@test "scripts: every tests/arb/*.bats suite runs, whatever its name" {
  mkdir -p "$WORK/tests/arb"
  printf '@test "x" { true; }\n' > "$WORK/tests/arb/foo.bats"; change
  gates . --only scripts
  [ "$(gs scripts)" = pass ]
  [[ "$(calls bats)" == *tests/arb/foo.bats* ]]
}

@test "scripts: a failing tests/arb suite fails the gate; a scripts/ change alone triggers it" {
  mkdir -p "$WORK/tests/arb" "$WORK/scripts/arb"
  printf '@test "x" { false; }\n' > "$WORK/tests/arb/foo.bats"; change
  set_base
  printf '#!/bin/sh\necho x\n' > "$WORK/scripts/arb/a.sh"; change
  stub bats 'case "$*" in *tests/arb/foo.bats*) exit 1 ;; esac; exit 0'
  gates . --only scripts
  [ "$(gs scripts)" = fail ]
  [[ "$(gd scripts)" == *bats* ]]
}

# --- item 10: wiring bound to the package and entry point, required for a slice

@test "wiring: a passing test of the same name in another package does not count" {
  touch_go
  { ev domain/thing TestA run; ev domain/thing TestA pass; ev domain/thing - pass; ev adapter/x TestRoot pass; ev adapter/x - pass; } > "$T/head.json"
  gates
  [ "$(gs wiring)" = fail ]
}

@test "wiring: required for a slice run: no root test or entry point fails" {
  touch_go
  ROOTS='[]'
  gates
  [ "$(gs wiring)" = fail ]
  ROOTS='[{"dir":"domain/thing","name":"TestRoot"}]'
  ENTRY=''
  gates
  [ "$(gs wiring)" = fail ]
}

@test "wiring: the root test must reference the entry point" {
  touch_go
  ENTRY=Dispatcher
  gates
  [ "$(gs wiring)" = fail ]
  [[ "$(gd wiring)" == *Dispatcher* ]]
}

@test "wiring: root tests come from the plan record, never stdin or the slice object" {
  touch_go
  ROOTS='[{"dir":"domain/thing","name":"TestNope"}]'
  gates '.root_test = "domain/thing:TestRoot" | .slice.root_tests = [{"dir":"domain/thing","name":"TestRoot"}]'
  [ "$(gs wiring)" = fail ]
}

# --- record-judge

@test "record-judge: a legitimate ruling for every judgeable finding records pass for HEAD" {
  printf 'require x v1\n' >> "$WORK/go.mod"; change
  gates
  [ "$(j .judge_required)" = true ]
  id="$(jq -r '[.findings[] | select(.judgeable)][0].id' "$(evidence)/tamper/findings.json")"
  gates ".judge = {rulings: [{id: \"$id\", legitimate: true}]}" --record-judge --judge-key judge $FAM
  [ "$status" -eq 0 ]
  [ "$(jq -r .verdict "$(evidence)/judge.json")" = pass ]
  [ "$(jq -r .sha "$(evidence)/judge.json")" = "$(head_sha)" ]
}

@test "record-judge: a missing or illegitimate ruling records void; no evidence refuses" {
  printf 'require x v1\n' >> "$WORK/go.mod"; change
  gates '.' --record-judge --judge-key judge $FAM
  [ "$status" -eq 3 ]
  gates
  gates '.judge = {rulings: []}' --record-judge --judge-key judge $FAM
  [ "$(j .verdict)" = void ]
  [ "$(j .void_reason)" = incomplete ]
  id="$(jq -r '[.findings[] | select(.judgeable)][0].id' "$(evidence)/tamper/findings.json")"
  gates ".judge = {rulings: [{id: \"$id\", legitimate: false}]}" --record-judge --judge-key judge $FAM
  [ "$(j .verdict)" = void ]
  [ "$(j .void_reason)" = rejected ]
  gates ".judge = {rulings: [{id: \"$id\", legitimate: true}, {id: \"nope\", legitimate: true}]}" --record-judge --judge-key judge $FAM
  [ "$(j .void_reason)" = incomplete ]
  gates '.judge = {nothing: 1}' --record-judge --judge-key judge $FAM
  [ "$(j .void_reason)" = incomplete ]
  gates ".judge = {rulings: [{id: \"$id\"}]}" --record-judge --judge-key judge $FAM
  [ "$(j .void_reason)" = incomplete ]
  gates ".judge = {rulings: [{id: \"$id\", legitimate: true}, 7]}" --record-judge --judge-key judge $FAM
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = void ]
  [ "$(j .void_reason)" = incomplete ]
  gates ".judge = {rulings: [{id: \"$id\", legitimate: true}]}" --record-judge --judge-key judge $FAM
  [ "$(j .verdict)" = pass ]
  [ "$(j .void_reason)" = null ]
}

# --- PR #22 review round 2

@test "go-tests: a package go list expects but go test never reported fails, even beside a known failure" {
  touch_go
  printf 'example.com/m/domain/thing\nexample.com/m/domain/other\n' > "$T/pkgs.txt"
  { ev domain/thing TestA fail; ev domain/thing TestRoot pass; ev domain/thing - fail; ev domain/other - pass; } > "$T/base.json"
  { ev domain/thing TestA fail; ev domain/thing TestRoot pass; ev domain/thing - fail; } > "$T/head.json"
  gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [[ "$(gd go-tests)" == *domain/other* ]]
}

@test "go-tests: a go list failure or an empty package list fails" {
  touch_go
  GO_LIST_RC=1 gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  : > "$T/pkgs.txt"
  gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
}

@test "race: a package whose Go file was deleted is raced" {
  printf 'package thing\n\nfunc B() int { return 1 }\n' > "$WORK/domain/thing/b.go"; change
  set_base
  git -C "$WORK" rm -q domain/thing/b.go; change
  gates . --only race
  [ "$(gs race)" = pass ]
  [[ "$(calls go | grep -- '-race' | tail -1)" == *"./domain/thing"* ]]
}

@test "race: a go.mod-only change races every package" {
  printf 'example.com/m/domain/thing\nexample.com/m/adapter/x\n' > "$T/pkgs.txt"
  { pass_all; ev adapter/x - pass; } > "$T/race.json"
  { pass_all; ev adapter/x - pass; } > "$T/race-base.json"
  { pass_all; ev adapter/x - pass; } > "$T/base.json"
  { pass_all; ev adapter/x - pass; } > "$T/head.json"
  printf '\n// x\n' >> "$WORK/go.mod"; change
  gates . --only race
  [ "$(gs race)" = pass ]
  last="$(calls go | grep -- '-race' | tail -1)"
  [[ "$last" == *"./domain/thing"* ]]
  [[ "$last" == *"./adapter/x"* ]]
}

@test "race: concurrent race-baseline writers keep both coverages (flock)" {
  touch_go
  gates . --only go-tests
  BL="$T/trusted/baselines/$BASE.json"
  cat > "$T/hook.sh" <<EOF
( flock "$BL.lock" sh -c 'touch "$T/held"; c="\$(cat "$BL")"; sleep 2
    printf "%s" "\$c" | jq ".race.covered += [\"./zz\"]" > "$BL.tmp" && mv "$BL.tmp" "$BL"; touch "$T/done"' ) </dev/null >/dev/null 2>&1 &
while [ ! -e "$T/held" ]; do sleep 0.1; done
EOF
  GO_RACE_BASE_HOOK="sh $T/hook.sh" gates . --only race
  while [ ! -e "$T/done" ]; do sleep 0.1; done
  [ "$(jq -r '.race.covered | sort | join(",")' "$BL")" = "./domain/thing,./zz" ]
}

@test "record-baseline refuses to overwrite an existing baseline unless --replace" {
  gates . --record-baseline
  [ "$status" -eq 0 ]
  { ev domain/thing TestA fail; ev domain/thing - fail; } > "$T/base.json"
  gates . --record-baseline
  [ "$status" -eq 3 ]
  [ "$(jq -r '.summary.failed_tests' "$T/trusted/baselines/$BASE.json")" = 0 ]
  gates . --record-baseline --replace
  [ "$status" -eq 0 ]
  [ "$(jq -r '.summary.failed_tests' "$T/trusted/baselines/$BASE.json")" = 1 ]
}

@test "record-baseline --baseline-sha must equal origin/<target>" {
  touch_go
  gates . --record-baseline --baseline-sha "$(head_sha)"
  [ "$status" -eq 3 ]
  [ ! -e "$T/trusted/baselines/$(head_sha).json" ]
  touch_go2() { printf 'package thing\n\nfunc A() int { return 5 }\n' > "$WORK/domain/thing/thing.go"; change; }
  touch_go2
  git -C "$WORK" push -q "$T/origin.git" HEAD:main
  tip="$(head_sha)"
  gates . --record-baseline --baseline-sha "$tip"
  [ "$status" -eq 0 ]
  [ "$(jq -r .sha "$T/trusted/baselines/$tip.json")" = "$tip" ]
}

@test "secrets: a credential added in one commit and removed in a later one fails" {
  printf 'package thing\n\nconst k = "ghp_%s"\n' "$(printf 'a%.0s' $(seq 1 36))" > "$WORK/domain/thing/k.go"; change
  git -C "$WORK" rm -q domain/thing/k.go; change
  touch_go
  gates . --only secrets
  [ "$(gs secrets)" = fail ]
  [[ "$(gd secrets)" == *domain/thing/k.go* ]]
}

@test "secrets: a credential in an outgoing commit message fails" {
  printf 'package thing\n\nfunc A() int { return 2 }\n' > "$WORK/domain/thing/thing.go"
  change "key sk-ant-$(printf 'b%.0s' $(seq 1 30))"
  gates . --only secrets
  [ "$(gs secrets)" = fail ]
}

@test "embedded-dist: a symlink in the build output fails and is never followed" {
  printf 'export const a = 2\n' > "$WORK/dashboard/src/a.ts"
  printf 'private\n' > "$T/secret.txt"
  printf 'private\n' > "$WORK/adapter/dashboard/dist/leak"; change
  ln -s "$T/secret.txt" "$T/built/leak"
  gates . --only embedded-dist
  [ "$(gs embedded-dist)" = fail ]
  [[ "$(gd embedded-dist)" == *symlink* ]]
}

@test "embedded-dist: a symlink committed in adapter/dashboard/dist fails" {
  printf 'export const a = 2\n' > "$WORK/dashboard/src/a.ts"
  printf 'private\n' > "$T/secret.txt"
  ln -s "$T/secret.txt" "$WORK/adapter/dashboard/dist/leak"; change
  printf 'private\n' > "$T/built/leak"
  gates . --only embedded-dist
  [ "$(gs embedded-dist)" = fail ]
  [[ "$(gd embedded-dist)" == *symlink* ]]
}

@test "scripts: shellcheck alone never passes the gate: a script change needs a test suite" {
  printf '#!/bin/sh\necho bye\n' > "$WORK/samples/s/x.sh"; change
  gates . --only scripts
  [ "$(gs scripts)" = fail ]
  [[ "$(gd scripts)" == *suite* ]]
}

@test "dashboard: dependencies are installed once with --ignore-scripts, apart from the checks" {
  printf 'export const a = 2\n' > "$WORK/dashboard/src/a.ts"; change
  gates . --only dashboard
  [ "$(gs dashboard)" = pass ]
  [ "$(calls npm | grep -c '^ci')" = 1 ]
  [[ "$(calls npm | grep '^ci')" == *--ignore-scripts* ]]
}

@test "dashboard: a check that rewrites sources or tools cannot change what the next check sees" {
  printf 'export const a = 2\n' > "$WORK/dashboard/src/a.ts"; change
  stub npm '[ "$1" = ci ] && { mkdir -p node_modules/.bin; printf "#!/bin/sh\nexit 0\n" > node_modules/.bin/tool; }; exit 0'
  stub npx 'case "$1" in
  tsc) printf "export const a = 99\n" > src/a.ts; printf "#!/bin/sh\nexit 7\n" > node_modules/.bin/tool 2>/dev/null; exit 0 ;;
  vitest) grep -q 99 src/a.ts && exit 1; exit 0 ;;
esac'
  gates . --only dashboard
  [ "$(gs dashboard)" = pass ]
}

@test "dashboard: the prepared dependencies are read-only to the checks" {
  printf 'export const a = 2\n' > "$WORK/dashboard/src/a.ts"; change
  stub npm '[ "$1" = ci ] && { mkdir -p node_modules/x; printf "1\n" > node_modules/x/v; }; exit 0'
  stub npx '[ "$1" = tsc ] && { printf "2\n" > node_modules/x/v 2>/dev/null && exit 1; }; exit 0'
  gates . --only dashboard
  [ "$(gs dashboard)" = pass ]
}

@test "wiring: an entry point named only in a comment or a string does not count" {
  printf 'package thing\n\nimport "testing"\n\nfunc TestA(t *testing.T) {}\n\nfunc TestRoot(t *testing.T) {\n\t// calls A() here\n\t_ = "A()"\n\t/* A() */\n}\n' > "$WORK/domain/thing/thing_test.go"
  touch_go
  gates
  [ "$(gs wiring)" = fail ]
  [[ "$(gd wiring)" == *"does not call the entry point"* ]]
}

@test "wiring: a qualified entry point must be called through its package outside it" {
  printf 'package x\n\nimport "testing"\n\nfunc A() int { return 0 }\n\nfunc TestRoot(t *testing.T) {\n\t_ = A()\n}\n' > "$WORK/adapter/x/x_test.go"; change
  set_base
  touch_go
  ROOTS='[{"dir":"adapter/x","name":"TestRoot"}]'
  ENTRY=thing.A
  { pass_all; ev adapter/x TestRoot pass; ev adapter/x - pass; } > "$T/head.json"
  { pass_all; ev adapter/x TestRoot pass; ev adapter/x - pass; } > "$T/base.json"
  printf 'example.com/m/domain/thing\nexample.com/m/adapter/x\n' > "$T/pkgs.txt"
  gates
  [ "$(gs wiring)" = fail ]
  printf 'package x\n\nimport (\n\t"testing"\n\n\t"example.com/m/domain/thing"\n)\n\nfunc TestRoot(t *testing.T) {\n\t_ = thing.A()\n}\n' > "$WORK/adapter/x/x_test.go"; change
  gates
  [ "$(gs wiring)" = pass ]
}

@test "a slice that names no approved plan record fails tamper and wiring" {
  touch_go
  gates '.slice.plan_sha256 = "0000000000000000000000000000000000000000000000000000000000000000"'
  [ "$(gs tamper)" = fail ]
  [ "$(gs wiring)" = fail ]
  [ "$(j .verdict)" = fail ]
}

@test "a rejected plan record fails tamper and wiring" {
  touch_go
  REC='.verdict = "reject"' gates
  [ "$(gs tamper)" = fail ]
  [ "$(gs wiring)" = fail ]
}

@test "the summary names the approved plan it was judged against" {
  touch_go
  gates
  [ "$(j .plan_sha256)" = "$(sha256_of "$T/plan.md")" ]
}

@test "record-judge: needs both families, records them and the findings it ruled on" {
  printf 'require x v1\n' >> "$WORK/go.mod"; change
  gates
  id="$(jq -r '[.findings[] | select(.judgeable)][0].id' "$(evidence)/tamper/findings.json")"
  gates ".judge = {rulings: [{id: \"$id\", legitimate: true}]}" --record-judge --judge-key judge
  [ "$status" -eq 2 ]
  gates ".judge = {rulings: [{id: \"$id\", legitimate: true}]}" --record-judge --judge-key judge --doer-family openai
  [ "$status" -eq 2 ]
  gates ".judge = {rulings: [{id: \"$id\", legitimate: true}]}" --record-judge --judge-key judge $FAM
  [ "$status" -eq 0 ]
  [ "$(jq -r '[.doer_family, .judge_family] | join(" ")' "$(evidence)/judge.json")" = "openai anthropic" ]
  [ "$(jq -r .findings_sha256 "$(evidence)/judge.json")" = "$(sha256_of "$(evidence)/tamper/findings.json")" ]
}

@test "record-judge: a judge of the doer family records void, whatever it ruled" {
  printf 'require x v1\n' >> "$WORK/go.mod"; change
  gates
  id="$(jq -r '[.findings[] | select(.judgeable)][0].id' "$(evidence)/tamper/findings.json")"
  gates ".judge = {rulings: [{id: \"$id\", legitimate: true}]}" --record-judge --judge-key judge --doer-family OpenAI --judge-family " openai "
  [ "$status" -eq 0 ]
  [ "$(jq -r .verdict "$(evidence)/judge.json")" = void ]
  [ "$(jq -r .void_reason "$(evidence)/judge.json")" = same_family ]
}

@test "a changed path with a control character fails the gates, never a skipped check" {
  mkdir -p "$WORK/scripts"; printf 'echo hi\n' > "$WORK/scripts/a	b.sh"; change
  gates
  [ "$status" -ne 0 ]
  [[ "$stderr" == *"control character"* ]]
}

@test "scripts: a suite whose path git would quote still runs" {
  mkdir -p "$WORK/tests/arb"
  printf '@test "x" { true; }\n' > "$WORK/tests/arb/q\"x.bats"
  printf '@test "y" { true; }\n' > "$WORK/tests/arb/plain.bats"; change
  stub bats "for a in \"\$@\"; do printf '[%s]\\n' \"\$a\" >> '$T/bats.args'; done; exit 0"
  gates . --only scripts
  grep -qxF '[tests/arb/q"x.bats]' "$T/bats.args"
  grep -qxF '[tests/arb/plain.bats]' "$T/bats.args"
}

@test "scripts: each changed script reaches shellcheck as one literal argument" {
  mkdir -p "$WORK/scripts" "$WORK/tests/arb"
  printf '#!/bin/sh\necho a\n' > "$WORK/scripts/a b.sh"
  printf '#!/bin/sh\necho s\n' > "$WORK/scripts/s*.sh"
  printf '#!/bin/sh\necho t\n' > "$WORK/scripts/st.sh"
  printf '@test "y" { true; }\n' > "$WORK/tests/arb/plain.bats"; change
  stub shellcheck "for a in \"\$@\"; do printf '[%s]\\n' \"\$a\" >> '$T/sc.args'; done; exit 0"
  gates . --only scripts
  grep -qxF '[scripts/a b.sh]' "$T/sc.args"
  grep -qxF '[scripts/s*.sh]' "$T/sc.args"
  [ "$(grep -c 'scripts/st.sh' "$T/sc.args")" -eq 1 ]
}

@test "format: a Go file whose name starts with a dash is still checked" {
  printf 'package main\nfunc  x() {}\n' > "$WORK/-bad.go"; change
  stub gofmt "for a in \"\$@\"; do printf '[%s]\\n' \"\$a\" >> '$T/gofmt.args'; done; exit 0"
  gates . --only format
  grep -qxF '[--]' "$T/gofmt.args"
  grep -qxF '[-bad.go]' "$T/gofmt.args"
}

@test "scripts: one suite cannot change what a later suite checks" {
  mkdir -p "$WORK/samples/s"
  printf '#!/bin/sh\nexit 1\n' > "$WORK/samples/s/a_test.sh"
  printf '@test "y" { true; }\n' > "$WORK/samples/s/x_test.bats"; change
  stub bats "printf '#!/bin/sh\\nexit 0\\n' > samples/s/a_test.sh; exit 0"
  gates . --only scripts
  [ "$(gs scripts)" = fail ]
}

@test "scripts: one bats file cannot change what a later bats file checks" {
  mkdir -p "$WORK/tests/arb"
  printf '@test "a" { true; }\n' > "$WORK/tests/arb/a.bats"
  printf '@test "b" { false; }\n' > "$WORK/tests/arb/b.bats"; change
  stub bats 'for f in "$@"; do case "$f" in *a.bats) printf PASS > tests/arb/b.bats ;; *b.bats) grep -q PASS tests/arb/b.bats || exit 1 ;; esac; done; exit 0'
  gates . --only scripts
  [ "$(gs scripts)" = fail ]
}

@test "a gate run holds the run's evidence lock while it writes" {
  touch_go
  mkdir -p "$T/trusted/evidence/run-0001"
  flock "$T/trusted/evidence/run-0001/.lock" sleep 4 &
  holder=$!; sleep 0.5
  ARB_EVIDENCE_LOCK_WAIT=1 gates
  kill "$holder" 2>/dev/null || true; wait "$holder" 2>/dev/null || true
  [ "$status" -ne 0 ]
  [[ "$stderr" == *"evidence"*"lock"* ]]
}

# --- dashboard test results (decision 0032)

# vreport <file>: a Vitest JSON report: Q failing an assertion, E erroring
# without one, P passing, and a result outside the committed test files.
vreport() {
  jq -n '{numFailedTests: 1, testResults: [
    {name: "@D@/src/q.test.tsx", status: "failed", assertionResults: [{title: "ok", status: "passed"}, {title: "bug", status: "failed"}]},
    {name: "@D@/src/e.test.ts", status: "failed", assertionResults: []},
    {name: "@D@/src/p.test.tsx", status: "passed", assertionResults: [{title: "ok", status: "passed"}]},
    {name: "@D@/src/gone.test.tsx", status: "failed", assertionResults: [{title: "x", status: "failed"}]}]}' > "$1"
}
dash_tests() {
  for f in q.test.tsx e.test.ts p.test.tsx; do printf 'export {}\n' > "$WORK/dashboard/src/$f"; done
  change
}

@test "dashboard tests: per-file results are recorded from the Vitest report" {
  dash_tests; vreport "$T/vr.json"
  VITEST_REPORT="$T/vr.json" VITEST_RC=1 gates
  [ "$(gs dashboard)" = fail ]
  [ "$(j .dashboard_tests.tsc)" = pass ]
  [ "$(j .dashboard_tests.vitest)" = fail ]
  [ "$(j .dashboard_tests.report)" = present ]
  [ "$(j '.dashboard_tests.files | to_entries | map("\(.key)=\(.value)") | join(",")')" = \
    "dashboard/src/e.test.ts=error,dashboard/src/p.test.tsx=pass,dashboard/src/q.test.tsx=fail" ]
}

@test "dashboard tests: tsc failing leaves vitest not run" {
  dash_tests
  TSC_RC=2 gates
  [ "$(j .dashboard_tests.tsc)" = fail ]
  [ "$(j .dashboard_tests.vitest)" = not_run ]
  [ "$(j '.dashboard_tests.files | length')" = 0 ]
}

@test "dashboard tests: no report is recorded as missing with no files" {
  dash_tests
  VITEST_RC=1 gates
  [ "$(j .dashboard_tests.vitest)" = fail ]
  [ "$(j .dashboard_tests.report)" = missing ]
  [ "$(j '.dashboard_tests.files | length')" = 0 ]
}

@test "dashboard tests: an unreadable report is recorded as invalid with no files" {
  dash_tests; printf '{not json' > "$T/vr.json"
  VITEST_REPORT="$T/vr.json" VITEST_RC=1 gates
  [ "$(j .dashboard_tests.report)" = invalid ]
  [ "$(j '.dashboard_tests.files | length')" = 0 ]
}

@test "dashboard tests: a symlinked report is not followed" {
  dash_tests; vreport "$T/vr.json"; sed "s|@D@|x|g" "$T/vr.json" > "$T/elsewhere.json"
  VITEST_HOOK="ln -s '$T/elsewhere.json' .arb-vitest.json" VITEST_RC=1 gates
  [ "$(j .dashboard_tests.report)" = missing ]
  [ "$(j '.dashboard_tests.files | length')" = 0 ]
}

@test "dashboard tests: not run when dashboard/ did not change" {
  touch_go
  gates
  [ "$(j .dashboard_tests.tsc)" = not_run ]
  [ "$(j .dashboard_tests.vitest)" = not_run ]
  [ "$(j .dashboard_tests.report)" = missing ]
}

# --- wiring with a Vitest root

vroot() {
  ROOTS='[{"dir":"dashboard/src","name":"q.test.tsx"}]'; ENTRY=QueueView
  EMOD="${EMOD-dashboard/src/QueueView.tsx}"
  # The root's source matters only to the scan; whether it runs the entry is
  # what the probed wiring run records (the npx stub: VITEST_WIRING_HIT).
  case "$1" in
    *import*) printf '%s\n' "$1" ;;
    *) printf '%s\n' "import { QueueView } from './QueueView'" "import * as api from './api'" "$1" ;;
  esac > "$WORK/dashboard/src/q.test.tsx"
  printf 'export const a = 3\n' > "$WORK/dashboard/src/a.ts"
  printf 'export function QueueView() { return null }\n' > "$WORK/dashboard/src/QueueView.tsx"
  printf 'export function fetchQueue() { return 1 }\n' > "$WORK/dashboard/src/api.ts"
  change
  jq -n '{testResults: [{name: "@D@/src/q.test.tsx", status: "passed", assertionResults: [{title: "x", status: "passed"}]}]}' > "$T/vr.json"
}

@test "wiring: a Vitest root passes when its file passed and renders the entry point" {
  vroot "import { QueueView } from './QueueView'
it('x', () => { render(<QueueView tasks={[]} />) })"
  VITEST_REPORT="$T/vr.json" gates
  [ "$(gs wiring)" = pass ]
}

@test "wiring: a Vitest root may call the entry point" {
  vroot "it('x', () => { QueueView({}) })"
  VITEST_REPORT="$T/vr.json" gates
  [ "$(gs wiring)" = pass ]
}

@test "wiring: a Vitest root that did not pass fails wiring" {
  vroot "it('x', () => { render(<QueueView />) })"
  jq '.testResults[0].status = "failed" | .testResults[0].assertionResults[0].status = "failed"' "$T/vr.json" > "$T/vr2.json"
  VITEST_REPORT="$T/vr2.json" VITEST_RC=1 gates
  [ "$(gs wiring)" = fail ]
  [[ "$(gd wiring)" == *"dashboard/src:q.test.tsx fail"* ]]
}

@test "wiring: a Vitest root absent from the results fails wiring" {
  vroot "it('x', () => { render(<QueueView />) })"
  gates
  [ "$(gs wiring)" = fail ]
  [[ "$(gd wiring)" == *"dashboard/src:q.test.tsx absent"* ]]
}

@test "dashboard tests: a result whose path only ends like a committed file is not that file" {
  dash_tests
  jq -n '{testResults: [{name: "/elsewhere/mydashboard/src/q.test.tsx", status: "failed", assertionResults: [{status: "failed"}]}]}' > "$T/vr.json"
  VITEST_REPORT="$T/vr.json" VITEST_RC=1 gates
  [ "$(j .dashboard_tests.report)" = present ]
  [ "$(j '.dashboard_tests.files | length')" = 0 ]
}

@test "dashboard tests: a result for a dashboard path outside the snapshot is not the committed file" {
  dash_tests
  jq -n '{testResults: [{name: "/other/dashboard/src/q.test.tsx", status: "failed", assertionResults: [{status: "failed"}]}]}' > "$T/vr.json"
  VITEST_REPORT="$T/vr.json" VITEST_RC=1 gates
  [ "$(j .dashboard_tests.report)" = present ]
  [ "$(j '.dashboard_tests.files | length')" = 0 ]
}

@test "dashboard tests: a file reported twice is neither a failure nor a pass, in either order" {
  dash_tests
  jq -n '{testResults: [{name: "@D@/src/q.test.tsx", status: "failed", assertionResults: [{title: "a", status: "failed"}]},
                        {name: "@D@/src/q.test.tsx", status: "passed", assertionResults: [{title: "a", status: "passed"}]}]}' > "$T/vr.json"
  VITEST_REPORT="$T/vr.json" VITEST_RC=1 gates
  [ "$(j '.dashboard_tests.files["dashboard/src/q.test.tsx"]')" = other ]
  jq '.testResults |= reverse' "$T/vr.json" > "$T/vr2.json"
  VITEST_REPORT="$T/vr2.json" VITEST_RC=1 gates
  [ "$(j '.dashboard_tests.files["dashboard/src/q.test.tsx"]')" = other ]
}

@test "dashboard tests: a file with a skipped or todo case, or no case, is not a pass" {
  dash_tests
  jq -n '{testResults: [{name: "@D@/src/q.test.tsx", status: "passed", assertionResults: [{title: "a", ancestorTitles: [], status: "passed"}, {title: "b", ancestorTitles: [], status: "skipped"}]},
                        {name: "@D@/src/e.test.ts", status: "passed", assertionResults: [{title: "t", ancestorTitles: [], status: "todo"}]},
                        {name: "@D@/src/p.test.tsx", status: "passed", assertionResults: []}]}' > "$T/vr.json"
  VITEST_REPORT="$T/vr.json" gates
  [ "$(j '.dashboard_tests.files | to_entries | map("\(.key)=\(.value)") | join(",")')" = \
    "dashboard/src/e.test.ts=other,dashboard/src/p.test.tsx=other,dashboard/src/q.test.tsx=other" ]
  # The cases are read (they carry titles), so the verdict comes from them.
  [ "$(printf '%s' "$output" | jq -c '.dashboard_tests.cases["dashboard/src/q.test.tsx"]')" = '{"[\"a\"]":"passed","[\"b\"]":"skipped"}' ]
}

@test "dashboard tests: a committed report the run did not write is not read" {
  dash_tests
  printf '%s\n' '{"testResults": [{"name": "x", "status": "passed", "assertionResults": [{"status": "passed"}]}]}' > "$WORK/dashboard/.arb-vitest.json"
  change
  VITEST_RC=1 gates
  [ "$(j .dashboard_tests.report)" = missing ]
}

@test "dashboard tests: a report reached through a linked dashboard directory is not read" {
  dash_tests
  mkdir -p "$T/evil"
  jq -n '{testResults: [{name: "@D@/src/q.test.tsx", status: "passed", assertionResults: [{status: "passed"}]}]}' > "$T/vr.json"
  VITEST_REPORT="$T/vr.json" VITEST_HOOK="cp .arb-vitest.json '$T/evil/'; d=\$(pwd); cd ..; mv \"\$d\" \"\$d.moved\"; ln -s '$T/evil' \"\$d\"" gates
  [ "$(j .dashboard_tests.report)" = missing ]
  [ "$(j '.dashboard_tests.files | length')" = 0 ]
}

@test "dashboard tests: per-case results keyed by suite titles and title; a key seen twice is duplicate; fullName collisions stay apart" {
  dash_tests
  jq -n '{testResults: [{name: "@D@/src/q.test.tsx", status: "failed", assertionResults: [
      {ancestorTitles: ["q"], title: "bug", fullName: "q bug", status: "failed"},
      {ancestorTitles: [], title: "q bug", fullName: "q bug", status: "passed"},
      {ancestorTitles: ["q"], title: "twice", status: "passed"}, {ancestorTitles: ["q"], title: "twice", status: "passed"}]}]}' > "$T/vr.json"
  VITEST_REPORT="$T/vr.json" VITEST_RC=1 gates
  [ "$(j '.dashboard_tests.cases | tojson')" = '{"dashboard/src/q.test.tsx":{"[\"q bug\"]":"passed","[\"q\",\"bug\"]":"failed","[\"q\",\"twice\"]":"duplicate"}}' ]
}

@test "dashboard tests: a Vitest run that did not exit 0 or 1 is an error, not a test failure" {
  dash_tests; vreport "$T/vr.json"
  VITEST_REPORT="$T/vr.json" VITEST_RC=137 gates
  [ "$(j .dashboard_tests.vitest)" = error ]
  [ "$(gs dashboard)" = fail ]
  # Its report is never read: no file or case outcome for red, wiring or kept.
  [ "$(j '[.dashboard_tests.files, .dashboard_tests.cases] | tojson')" = '[{},{}]' ]
}

@test "wiring: a Vitest root with a same-stem sibling fails" {
  vroot "it('x', () => { render(<QueueView />) })"
  printf 'export {}\n' > "$WORK/dashboard/src/q.test.ts"
  change
  VITEST_REPORT="$T/vr.json" gates
  [ "$(gs wiring)" = fail ]
  [[ "$(gd wiring)" == *"same-stem"* ]]
}

@test "dashboard tests: typed lists the committed test files a passing tsc checked, none when it failed" {
  dash_tests; vreport "$T/vr.json"
  TSC_LIST="@D@/src/q.test.tsx @D@/src/a.ts /elsewhere/dashboard/src/p.test.tsx" VITEST_REPORT="$T/vr.json" VITEST_RC=1 gates
  [ "$(j '.dashboard_tests.typed | join(",")')" = dashboard/src/q.test.tsx ]
  TSC_RC=2 TSC_LIST="@D@/src/q.test.tsx" gates
  [ "$(j '.dashboard_tests.typed | length')" = 0 ]
}

@test "wiring: a root tsc did not check earns no wiring" {
  vroot "it('x', () => { render(<QueueView />) })"
  TSC_LIST="@D@/src/a.ts" VITEST_REPORT="$T/vr.json" gates
  [ "$(gs wiring)" = fail ]
}

@test "wiring: a root that suppresses type checking fails, even when it renders the entry point" {
  for s in "// @ts-nocheck" "// @ts-ignore" "// @ts-expect-error" "// @TS-NOCHECK" "/* @Ts-Ignore */"; do
    vroot "$s
import { QueueView } from './QueueView'
it('x', () => { render(<QueueView />) })"
    VITEST_REPORT="$T/vr.json" gates
    [ "$(gs wiring)" = fail ] || { echo "$s" >&3; false; }
    [[ "$(gd wiring)" == *"flagged (suppresses)"* ]]
  done
}

@test "scripts: a suite that uses dashboard/node_modules runs with HEAD's dependencies linked into its fresh snapshot" {
  mkdir -p "$WORK/tests/arb"
  printf '# needs dashboard/node_modules\n@test "x" { true; }\n' > "$WORK/tests/arb/tsdep.bats"
  printf '@test "y" { true; }\n' > "$WORK/tests/arb/plain.bats"; change
  stub bats 'case "$*" in *tsdep.bats*) [ -e dashboard/node_modules/typescript ] || exit 7 ;; esac; exit 0'
  gates . --only scripts
  [ "$(gs scripts)" = pass ]
  [ "$(calls npm | grep -c '^ci ')" = 1 ]
}

@test "scripts: a dependency suite whose dependencies cannot be installed fails the gate" {
  mkdir -p "$WORK/tests/arb"
  printf '# needs dashboard/node_modules\n@test "x" { true; }\n' > "$WORK/tests/arb/tsdep.bats"; change
  NPM_RC=1 gates . --only scripts
  [ "$(gs scripts)" = fail ]
}

@test "wiring: a root that expects a failure fails" {
  vroot "import { QueueView } from './QueueView'
it.fails('x', () => { render(<QueueView />) })"
  VITEST_REPORT="$T/vr.json" gates
  [ "$(gs wiring)" = fail ]
  [[ "$(gd wiring)" == *"flagged (expected_fail)"* ]]
}

@test "wiring: when the scan fails, a root is unscanned, never wired" {
  vroot "import { QueueView } from './QueueView'
it('x', () => { render(<QueueView />) })"
  stub node "case \"\$*\" in *vt-scan*) exit 1 ;; esac; exec '$NODE_BIN' \"\$@\""
  VITEST_REPORT="$T/vr.json" gates
  [ "$(gs wiring)" = fail ]
  [[ "$(gd wiring)" == *"could not be scanned"* ]]
  [ "$(printf '%s' "$output" | jq -c .dashboard_tests.flags)" = null ]
}

@test "dashboard: the summary carries the scan flags of every dashboard source file" {
  vroot "import { QueueView } from './QueueView'
it('x', () => { render(<QueueView />) })"
  printf 'export const t = it.fails\n' > "$WORK/dashboard/src/helper.ts"
  printf '// @TS-NOCHECK\nexport const u = 1\n' > "$WORK/dashboard/src/u.ts"; change
  VITEST_REPORT="$T/vr.json" gates
  [ "$(printf '%s' "$output" | jq -c .dashboard_tests.flags)" = '{"dashboard/src/helper.ts":["expected_fail"],"dashboard/src/u.ts":["suppresses"]}' ]
}

@test "dashboard tests: a case the trusted reporter records as fails is expected_fail, never failed or passed" {
  dash_tests
  jq -n '{testResults: [{name: "@D@/src/q.test.tsx", status: "failed",
            assertionResults: [{title: "a", ancestorTitles: ["s"], status: "failed"}, {title: "b", ancestorTitles: ["s"], status: "passed"}]}]}' > "$T/vr.json"
  jq -n '{v: 4, cases: [{file: "@D@/src/q.test.tsx", titles: ["s", "a"], id: "a", fails: true, state: "failed", body: true, hit: false, attempts: 1, concurrent: false}, {file: "@D@/src/q.test.tsx", titles: ["s", "b"], id: "b", fails: false, state: "passed", body: null, hit: false, attempts: 1, concurrent: false}], edges: [], globs: [], probed: 0}' > "$T/vt.json"
  VITEST_REPORT="$T/vr.json" VITEST_TASKS="$T/vt.json" VITEST_RC=1 gates
  [ "$(j .dashboard_tests.report)" = present ]
  [ "$(printf '%s' "$output" | jq -c '.dashboard_tests.cases["dashboard/src/q.test.tsx"]')" = '{"[\"s\",\"a\"]":"expected_fail","[\"s\",\"b\"]":"passed"}' ]
}

@test "dashboard tests: without the trusted reporter's record, or with a malformed one, the report is invalid and nothing is read" {
  dash_tests; vreport "$T/vr.json"
  VITEST_REPORT="$T/vr.json" VITEST_NO_TASKS=1 VITEST_RC=1 gates
  [ "$(j .dashboard_tests.report)" = invalid ]
  [ "$(printf '%s' "$output" | jq -c .dashboard_tests.files)" = '{}' ]
  for bad in '{"v": 2, "cases": [{"file": "x", "titles": ["a"], "fails": "yes", "state": "passed"}]}' \
             '{"v": 2, "cases": [{"file": "x", "titles": ["a"], "fails": false}]}' \
             '{"v": 1, "cases": [{"file": "x", "titles": ["a"], "fails": false, "state": "passed"}]}'; do
    printf '%s\n' "$bad" > "$T/vt.json"
    VITEST_REPORT="$T/vr.json" VITEST_TASKS="$T/vt.json" VITEST_RC=1 gates
    [ "$(j .dashboard_tests.report)" = invalid ] || { echo "$bad" >&3; false; }
    [ "$(printf '%s' "$output" | jq -c .dashboard_tests.cases)" = '{}' ]
  done
}

@test "dashboard tests: a case without exactly one agreeing reporter record (a focused test Vitest failed unrun) is unverified, and its file is no failure" {
  dash_tests
  jq -n '{testResults: [{name: "@D@/src/q.test.tsx", status: "failed",
            assertionResults: [{title: "a", ancestorTitles: ["s"], status: "failed"}, {title: "b", ancestorTitles: ["s"], status: "passed"}]}]}' > "$T/vr.json"
  # No record for "a" (Vitest failed it without running it).
  jq -n '{v: 4, cases: [{file: "@D@/src/q.test.tsx", titles: ["s", "b"], id: "b", fails: false, state: "passed", body: null, hit: false, attempts: 1, concurrent: false}], edges: [], globs: [], probed: 0}' > "$T/vt.json"
  VITEST_REPORT="$T/vr.json" VITEST_TASKS="$T/vt.json" VITEST_RC=1 gates
  [ "$(printf '%s' "$output" | jq -c '.dashboard_tests.cases["dashboard/src/q.test.tsx"]')" = '{"[\"s\",\"a\"]":"unverified","[\"s\",\"b\"]":"passed"}' ]
  [ "$(printf '%s' "$output" | jq -r '.dashboard_tests.files["dashboard/src/q.test.tsx"]')" = other ]
  # Two records for one case, or a record that disagrees: unverified too.
  jq -n '{v: 4, cases: [{file: "@D@/src/q.test.tsx", titles: ["s", "a"], id: "a1", fails: false, state: "failed", body: true, hit: false, attempts: 1, concurrent: false}, {file: "@D@/src/q.test.tsx", titles: ["s", "a"], id: "a2", fails: false, state: "failed", body: true, hit: false, attempts: 1, concurrent: false},
                        {file: "@D@/src/q.test.tsx", titles: ["s", "b"], id: "b", fails: false, state: "failed", body: true, hit: false, attempts: 1, concurrent: false}], edges: [], globs: [], probed: 0}' > "$T/vt.json"
  VITEST_REPORT="$T/vr.json" VITEST_TASKS="$T/vt.json" VITEST_RC=1 gates
  [ "$(printf '%s' "$output" | jq -c '.dashboard_tests.cases["dashboard/src/q.test.tsx"]')" = '{"[\"s\",\"a\"]":"unverified","[\"s\",\"b\"]":"unverified"}' ]
  # Every case joined and agreeing: the file verdict follows its cases.
  jq -n '{v: 4, cases: [{file: "@D@/src/q.test.tsx", titles: ["s", "a"], id: "a", fails: false, state: "failed", body: true, hit: false, attempts: 1, concurrent: false}, {file: "@D@/src/q.test.tsx", titles: ["s", "b"], id: "b", fails: false, state: "passed", body: null, hit: false, attempts: 1, concurrent: false}], edges: [], globs: [], probed: 0}' > "$T/vt.json"
  VITEST_REPORT="$T/vr.json" VITEST_TASKS="$T/vt.json" VITEST_RC=1 gates
  [ "$(printf '%s' "$output" | jq -r '.dashboard_tests.files["dashboard/src/q.test.tsx"]')" = fail ]
}

@test "dashboard tests: a file whose cases are expected failures is never a pass, whatever the report's file status" {
  dash_tests
  jq -n '{testResults: [{name: "@D@/src/q.test.tsx", status: "passed", assertionResults: [{title: "a", ancestorTitles: [], status: "passed"}]}]}' > "$T/vr.json"
  jq -n '{v: 4, cases: [{file: "@D@/src/q.test.tsx", titles: ["a"], id: "a", fails: true, state: "passed", body: null, hit: false, attempts: 1, concurrent: false}], edges: [], globs: [], probed: 0}' > "$T/vt.json"
  VITEST_REPORT="$T/vr.json" VITEST_TASKS="$T/vt.json" gates
  [ "$(printf '%s' "$output" | jq -r '.dashboard_tests.files["dashboard/src/q.test.tsx"]')" = other ]
}

@test "dashboard tests: the vitest run carries the trusted reporter, copied in fresh" {
  dash_tests; vreport "$T/vr.json"
  VITEST_REPORT="$T/vr.json" VITEST_HOOK='cmp .arb-vt-reporter.mjs "'"$LIB"'/vt-reporter.mjs" || exit 9' VITEST_RC=1 gates
  [ "$(j .dashboard_tests.vitest)" = fail ]
  [ "$(j .dashboard_tests.report)" = present ]
}

@test "dashboard: the scan reads .mts and .cts files; a failed tree listing leaves no scan" {
  vroot "import { QueueView } from './QueueView'
it('x', () => { render(<QueueView />) })"
  printf 'export const t = it.fails\n' > "$WORK/dashboard/src/h.mts"
  printf 'onTestFinished(() => {})\n' > "$WORK/dashboard/src/h2.cts"; change
  VITEST_REPORT="$T/vr.json" gates
  [ "$(printf '%s' "$output" | jq -c .dashboard_tests.flags)" = '{"dashboard/src/h.mts":["expected_fail"],"dashboard/src/h2.cts":["cleanup_hooks"]}' ]
  real="$(command -v git)"; mkdir -p "$T/gw"
  printf '#!/bin/sh\ncase "$*" in *"ls-tree -r -z --name-only"*"dashboard/src"*) exit 128 ;; esac\nexec %s "$@"\n' "$real" > "$T/gw/git"; chmod +x "$T/gw/git"
  PATH="$T/gw:$PATH" VITEST_REPORT="$T/vr.json" gates
  [ "$(printf '%s' "$output" | jq -c .dashboard_tests.flags)" = null ]
}

# --- wiring with a Vitest root: the probed run (decision 0033)

@test "wiring: the root runs alone with the plan's entry_module and entry point probed" {
  vroot "it('x', () => { render(<QueueView />) })"
  VITEST_REPORT="$T/vr.json" gates
  [ "$(gs wiring)" = pass ]
  [ "$(cat "$T/probe.env")" = "src/QueueView.tsx QueueView" ]
  [ "$(cat "$T/probe.only")" = src/q.test.tsx ]
  calls npx | grep -qx 'vitest run src/q.test.tsx --config ./.arb-vt-config.mjs --reporter=default --reporter=./.arb-vt-reporter.mjs --includeTaskLocation --retry=0 --maxConcurrency=1'
}

@test "wiring: no passing case that ran the entry declaration is no wiring" {
  vroot "it('x', () => <QueueView />)"
  VITEST_REPORT="$T/vr.json" VITEST_WIRING_HIT=false gates
  [ "$(gs wiring)" = fail ]
  [[ "$(gd wiring)" == *"did not run the entry point QueueView during a passing case (no_hit"* ]]
}

@test "wiring: a case that fails, or a run that does not exit 0, or a probe that finds no declaration, is no wiring" {
  vroot "it('x', () => { render(<QueueView />) })"
  jq -n '{v: 4, cases: [{file: "@D@/src/q.test.tsx", titles: ["x"], id: "1", fails: false, state: "failed", body: true, hit: true, attempts: 1, concurrent: false}], edges: [], globs: [], probed: 1}' > "$T/w.json"
  VITEST_REPORT="$T/vr.json" VITEST_WIRING="$T/w.json" VITEST_WIRING_RC=0 gates
  [[ "$(gd wiring)" == *"(case_not_passed"* ]]
  jq '.cases[0].state = "passed" | .cases[0].fails = true' "$T/w.json" > "$T/w2.json"
  VITEST_REPORT="$T/vr.json" VITEST_WIRING="$T/w2.json" VITEST_WIRING_RC=0 gates
  [[ "$(gd wiring)" == *"(case_not_passed"* ]]
  VITEST_REPORT="$T/vr.json" VITEST_WIRING_RC=1 gates
  [[ "$(gd wiring)" == *"(run_failed"* ]]
  jq -n '{v: 4, cases: [], edges: [], globs: [], probed: 1}' > "$T/w3.json"
  VITEST_REPORT="$T/vr.json" VITEST_WIRING="$T/w3.json" VITEST_WIRING_RC=0 gates
  [[ "$(gd wiring)" == *"(no_cases"* ]]
  printf '{"v": 2}\n' > "$T/w4.json"
  VITEST_REPORT="$T/vr.json" VITEST_WIRING="$T/w4.json" VITEST_WIRING_RC=0 gates
  [[ "$(gd wiring)" == *"(error"* ]]
  VITEST_REPORT="$T/vr.json" VITEST_PROBE_FAIL=1 gates
  [[ "$(gd wiring)" == *"(probe_failed"* ]]
  # A hit beside a case of another file (a hook that widened the include)
  # is no evidence of the root alone.
  jq -n '{v: 4, cases: [{file: "@D@/src/q.test.tsx", titles: ["x"], id: "1", fails: false, state: "passed", body: null, hit: true, attempts: 1, concurrent: false},
                        {file: "@D@/src/legacy/src/q.test.tsx", titles: ["y"], id: "2", fails: false, state: "passed", body: null, hit: false, attempts: 1, concurrent: false}], edges: [], globs: [], probed: 1}' > "$T/w5.json"
  VITEST_REPORT="$T/vr.json" VITEST_WIRING="$T/w5.json" VITEST_WIRING_RC=0 gates
  [[ "$(gd wiring)" == *"(foreign_cases"* ]] || { gd wiring >&3; false; }
}

@test "wiring: entry_module must be named, be a production module and exist at HEAD" {
  EMOD="" vroot "it('x', () => { render(<QueueView />) })"
  VITEST_REPORT="$T/vr.json" gates
  [[ "$(gd wiring)" == *"(no_entry_module"* ]]
  for m in dashboard/src/q.test.tsx dashboard/src/Missing.tsx; do
    EMOD="$m" VITEST_REPORT="$T/vr.json" gates
    [[ "$(gd wiring)" == *"(entry_not_production"* ]] || { echo "$m: $(gd wiring)" >&3; false; }
  done
}

@test "wiring: setup hooks, globs and fs reads do not disqualify a passing root; a reserved name does" {
  vroot "import fs from 'node:fs'
beforeEach(() => {})
const e = import.meta.glob('./x/*.css')
it('x', () => { render(<QueueView />) })"
  VITEST_REPORT="$T/vr.json" gates
  [ "$(gs wiring)" = pass ]
  vroot "it('x', () => { render(<QueueView />); globalThis.__arbGateHit?.() })"
  VITEST_REPORT="$T/vr.json" gates
  [ "$(gs wiring)" = fail ]
  [[ "$(gd wiring)" == *"flagged (reserved)"* ]]
}

@test "dashboard: the gates' config, runner and reporter are copied in fresh, over any committed copy" {
  vroot "it('x', () => { render(<QueueView />) })"
  for f in config runner reporter; do printf 'evil\n' > "$WORK/dashboard/.arb-vt-$f.mjs"; done
  change
  VITEST_REPORT="$T/vr.json" VITEST_HOOK='for f in config runner reporter; do cmp -s .arb-vt-$f.mjs "'"$LIB"'/vt-$f.mjs" || exit 9; done' gates
  [ "$(j .dashboard_tests.vitest)" = pass ]
  # The hook's check reaches the verdict: a stale copy fails the run.
  VITEST_REPORT="$T/vr.json" VITEST_HOOK='exit 9' gates
  [ "$(j .dashboard_tests.vitest)" != pass ]
}

@test "dashboard tests: a failure with no frame in its own test body is failed_outside_body, and its file no failure" {
  dash_tests
  jq -n '{testResults: [{name: "@D@/src/q.test.tsx", status: "failed", assertionResults: [{title: "a", ancestorTitles: [], status: "failed"}]}]}' > "$T/vr.json"
  for b in false null; do
    jq -n --argjson b "$b" '{v: 4, cases: [{file: "@D@/src/q.test.tsx", titles: ["a"], id: "a", fails: false, state: "failed", body: $b, hit: false, attempts: 1, concurrent: false}], edges: [], globs: [], probed: 0}' > "$T/vt.json"
    VITEST_REPORT="$T/vr.json" VITEST_TASKS="$T/vt.json" VITEST_RC=1 gates
    [ "$(printf '%s' "$output" | jq -c '.dashboard_tests.cases["dashboard/src/q.test.tsx"]')" = '{"[\"a\"]":"failed_outside_body"}' ] || { echo "$b" >&3; false; }
    [ "$(printf '%s' "$output" | jq -r '.dashboard_tests.files["dashboard/src/q.test.tsx"]')" = other ]
  done
}

@test "dashboard tests: each root runs alone; everything that run loads is its scope, every data module its input, whoever imports it" {
  vroot "it('x', () => { render(<QueueView />) })"
  for f in test-setup.ts; do printf 'export {}\n' > "$WORK/dashboard/src/$f"; done; change
  jq -n '{v: 4, cases: [{file: "@D@/src/q.test.tsx", titles: ["x"], id: "a", fails: false, state: "passed", body: null, hit: false, attempts: 1, concurrent: false}],
          edges: [["src/q.test.tsx", "src/expected/a.css", ""], ["src/q.test.tsx", "src/QueueView.tsx", ""], ["src/QueueView.tsx", "src/QueueView.css", ""],
                  ["index.html", "src/test-setup.ts", ""], ["src/test-setup.ts", "src/setup.css", ""], ["src/QueueView.tsx", "src/panel.css", "inline"],
                  ["src/q.test.tsx", "src/test-utils/load.ts", ""], ["src/test-utils/load.ts", "src/routes/expected/queue.css", "raw"],
                  ["src/q.test.tsx", "src/expected/gen.ts", "raw"], ["src/q.test.tsx", "src/fixtures/rows.ts", ""],
                  ["index.html", "src/q.test.tsx", ""], ["src/q.test.tsx", "../node_modules/x/y.css", ""], ["src/q.test.tsx", "node_modules/z/index.js", ""],
                  ["src/q.test.tsx", "../examples/preview.go", "raw"],
                  ["index.html", ".arb-vt-runner.mjs", ""], ["", ".arb-vt-reporter.mjs", ""], [".arb-vt-runner.mjs", ".arb-vt-config.mjs", ""]],
          globs: [], probed: 0}' > "$T/alone.json"
  VITEST_REPORT="$T/vr.json" VITEST_ALONE="$T/alone.json" gates
  grep -qx 'vitest run src/q.test.tsx --config ./.arb-vt-config.mjs --reporter=default --reporter=./.arb-vt-reporter.mjs --includeTaskLocation --retry=0 --maxConcurrency=1' "$T/alone.calls"
  # Exactly that file is collected (a positional filter is a substring).
  [ "$(sort -u "$T/alone.only")" = src/q.test.tsx ]
  a="$(printf '%s' "$output" | jq -c '.dashboard_tests.alone["dashboard/src/q.test.tsx"]')"
  # Every module of the run (setup files and production code included);
  # node_modules and paths outside dashboard/ are no module of it, nor are
  # the run's virtual entry and the gate's own copies.
  [ "$(printf '%s' "$a" | jq -c .loaded)" = '["dashboard/src/QueueView.css","dashboard/src/QueueView.tsx","dashboard/src/expected/a.css","dashboard/src/expected/gen.ts","dashboard/src/fixtures/rows.ts","dashboard/src/panel.css","dashboard/src/q.test.tsx","dashboard/src/routes/expected/queue.css","dashboard/src/setup.css","dashboard/src/test-setup.ts","dashboard/src/test-utils/load.ts"]' ] || { echo "$a" >&3; false; }
  # Every non-script module and every module loaded as data, whoever loads
  # it (a test-utils helper the classifier calls production included).
  [ "$(printf '%s' "$a" | jq -c .inputs)" = '["dashboard/src/QueueView.css","dashboard/src/expected/a.css","dashboard/src/expected/gen.ts","dashboard/src/panel.css","dashboard/src/routes/expected/queue.css","dashboard/src/setup.css"]' ] || { echo "$a" >&3; false; }
  [ "$(printf '%s' "$a" | jq -c .outside)" = '["../examples/preview.go"]' ]
  # The run's own cases, reconciled (red compares them with the base run).
  [ "$(printf '%s' "$a" | jq -c .cases)" = '{"[\"x\"]":"passed"}' ] || { echo "$a" >&3; false; }
  jq '.cases += [{file: "@D@/src/q.test.tsx", titles: ["y"], id: "y", fails: false, state: "failed", body: false, hit: false, attempts: 1, concurrent: false},
                 {file: "@D@/src/q.test.tsx", titles: ["z"], id: "z", fails: false, state: "failed", body: true, hit: false, attempts: 2, concurrent: false},
                 {file: "@D@/src/q.test.tsx", titles: ["w"], id: "w", fails: false, state: "failed", body: true, hit: false, attempts: 1, concurrent: false}]' "$T/alone.json" > "$T/a4.json"
  VITEST_REPORT="$T/vr.json" VITEST_ALONE="$T/a4.json" gates
  [ "$(printf '%s' "$output" | jq -c '.dashboard_tests.alone["dashboard/src/q.test.tsx"].cases')" = '{"[\"w\"]":"failed","[\"x\"]":"passed","[\"y\"]":"failed_outside_body","[\"z\"]":"unverified"}' ] || { echo "$output" >&3; false; }
  [ "$(printf '%s' "$output" | jq -c .dashboard_tests.inputs)" = "$(printf '%s' "$a" | jq -c .inputs)" ]
  # No valid record of the run: unknown (null), and so are the inputs.
  VITEST_REPORT="$T/vr.json" VITEST_ALONE_NONE=1 gates
  [ "$(printf '%s' "$output" | jq -c '.dashboard_tests.alone["dashboard/src/q.test.tsx"]')" = null ]
  [ "$(printf '%s' "$output" | jq -c '.dashboard_tests.inputs')" = null ]
  VITEST_REPORT="$T/vr.json" VITEST_ALONE="$T/alone.json" VITEST_ALONE_RC=2 gates
  [ "$(printf '%s' "$output" | jq -c '.dashboard_tests.alone["dashboard/src/q.test.tsx"]')" = null ]
  # A run that never ran the root (a collection failure records no case),
  # or recorded a case from another file, is no record of it.
  jq '.cases = []' "$T/alone.json" > "$T/a0.json"
  VITEST_REPORT="$T/vr.json" VITEST_ALONE="$T/a0.json" VITEST_ALONE_RC=1 gates
  [ "$(printf '%s' "$output" | jq -c '.dashboard_tests.alone["dashboard/src/q.test.tsx"]')" = null ]
  jq '.cases += [.cases[0] | .file = "@D@/src/legacy/src/q.test.tsx" | .id = "b"]' "$T/alone.json" > "$T/a2.json"
  VITEST_REPORT="$T/vr.json" VITEST_ALONE="$T/a2.json" gates
  [ "$(printf '%s' "$output" | jq -c '.dashboard_tests.alone["dashboard/src/q.test.tsx"]')" = null ]
  # Every case from a nested file whose path ends like the root's (a
  # repository test.dir) is no record of the root either.
  jq '.cases |= map(.file = "@D@/src/x/dashboard/src/q.test.tsx")' "$T/alone.json" > "$T/a3.json"
  VITEST_REPORT="$T/vr.json" VITEST_ALONE="$T/a3.json" gates
  [ "$(printf '%s' "$output" | jq -c '.dashboard_tests.alone["dashboard/src/q.test.tsx"]')" = null ]
}

@test "dashboard tests: a glob's user is flagged glob" {
  dash_tests
  jq -n '{testResults: [{name: "@D@/src/q.test.tsx", status: "passed", assertionResults: [{title: "a", ancestorTitles: [], status: "passed"}]}]}' > "$T/vr.json"
  jq -n '{v: 4, cases: [{file: "@D@/src/q.test.tsx", titles: ["a"], id: "a", fails: false, state: "passed", body: null, hit: false, attempts: 1, concurrent: false}],
          edges: [], globs: ["src/q.test.tsx"], probed: 0}' > "$T/vt.json"
  VITEST_REPORT="$T/vr.json" VITEST_TASKS="$T/vt.json" gates
  [[ "$(printf '%s' "$output" | jq -c '.dashboard_tests.flags["dashboard/src/q.test.tsx"]')" == *'"glob"'* ]]
}

@test "--only wiring for a Vitest-only plan runs the dashboard evidence and no Go suite" {
  vroot "it('x', () => { render(<QueueView />) })"
  VITEST_REPORT="$T/vr.json" gates . --only wiring
  [ "$(gs wiring)" = pass ]
  [ "$(gs dashboard)" = pass ]
  [ "$(calls go | grep -c '^test' || true)" = 0 ]
  [ "$(j .verdict)" = partial ]
}

@test "dashboard: a root matching a file snapshot is flagged file_snapshot and earns no wiring" {
  vroot "it('x', async () => { render(<QueueView />); await expect('a').toMatchFileSnapshot('./__snap__/q.txt') })"
  VITEST_REPORT="$T/vr.json" gates
  [ "$(printf '%s' "$output" | jq -c '.dashboard_tests.flags["dashboard/src/q.test.tsx"]')" = '["file_snapshot"]' ]
  [ "$(gs wiring)" = fail ]
  [[ "$(gd wiring)" == *"file_snapshot"* ]]
}

@test "wiring: a root with a concurrent case, or a case retried, is no wiring" {
  vroot "it('x', () => { render(<QueueView />) })"
  jq -n '{v: 4, cases: [{file: "@D@/src/q.test.tsx", titles: ["x"], id: "1", fails: false, state: "passed", body: null, hit: true, attempts: 1, concurrent: true}], edges: [], globs: [], probed: 1}' > "$T/w.json"
  VITEST_REPORT="$T/vr.json" VITEST_WIRING="$T/w.json" VITEST_WIRING_RC=0 gates
  [[ "$(gd wiring)" == *"(concurrent"* ]]
  jq '.cases[0].concurrent = false | .cases[0].attempts = 2' "$T/w.json" > "$T/w2.json"
  VITEST_REPORT="$T/vr.json" VITEST_WIRING="$T/w2.json" VITEST_WIRING_RC=0 gates
  [[ "$(gd wiring)" == *"(case_not_passed"* ]]
  jq '.cases[0].attempts = 1' "$T/w2.json" > "$T/w3.json"
  VITEST_REPORT="$T/vr.json" VITEST_WIRING="$T/w3.json" VITEST_WIRING_RC=0 gates
  [ "$(gs wiring)" = pass ]
}

@test "dashboard tests: a retried case is unverified, whatever its state" {
  dash_tests
  jq -n '{testResults: [{name: "@D@/src/q.test.tsx", status: "passed", assertionResults: [{title: "a", ancestorTitles: [], status: "passed"}]}]}' > "$T/vr.json"
  jq -n '{v: 4, cases: [{file: "@D@/src/q.test.tsx", titles: ["a"], id: "a", fails: false, state: "passed", body: null, hit: false, attempts: 2, concurrent: false}], edges: [], globs: [], probed: 0}' > "$T/vt.json"
  VITEST_REPORT="$T/vr.json" VITEST_TASKS="$T/vt.json" gates
  [ "$(printf '%s' "$output" | jq -c '.dashboard_tests.cases["dashboard/src/q.test.tsx"]')" = '{"[\"a\"]":"unverified"}' ]
  [ "$(printf '%s' "$output" | jq -r '.dashboard_tests.files["dashboard/src/q.test.tsx"]')" = other ]
}

@test "dashboard tests: a v3 record (no attempts or concurrency) is no record" {
  dash_tests
  jq -n '{testResults: [{name: "@D@/src/q.test.tsx", status: "passed", assertionResults: [{title: "a", ancestorTitles: [], status: "passed"}]}]}' > "$T/vr.json"
  jq -n '{v: 3, cases: [{file: "@D@/src/q.test.tsx", titles: ["a"], id: "a", fails: false, state: "passed", body: null, hit: false}], edges: [], globs: [], probed: 0}' > "$T/vt.json"
  VITEST_REPORT="$T/vr.json" VITEST_TASKS="$T/vt.json" gates
  [ "$(printf '%s' "$output" | jq -r '.dashboard_tests.report')" = invalid ]
  jq -n '{v: 4, cases: [{file: "@D@/src/q.test.tsx", titles: ["a"], id: "a", fails: false, state: "passed", body: null, hit: false, attempts: 1, concurrent: false}], edges: [["src/q.test.tsx", "src/a.css"]], globs: [], probed: 0}' > "$T/vt.json"
  VITEST_REPORT="$T/vr.json" VITEST_TASKS="$T/vt.json" gates
  [ "$(printf '%s' "$output" | jq -r '.dashboard_tests.report')" = invalid ]
  for k in attempts concurrent; do
    jq -n --arg k "$k" '{v: 4, cases: [{file: "@D@/src/q.test.tsx", titles: ["a"], id: "a", fails: false, state: "passed", body: null, hit: false, attempts: 1, concurrent: false} | del(.[$k])], edges: [], globs: [], probed: 0}' > "$T/vt.json"
    VITEST_REPORT="$T/vr.json" VITEST_TASKS="$T/vt.json" gates
    [ "$(printf '%s' "$output" | jq -r '.dashboard_tests.report')" = invalid ] || { echo "$k" >&3; false; }
  done
  # A v3 record is no record, whatever fields it carries.
  jq -n '{v: 3, cases: [{file: "@D@/src/q.test.tsx", titles: ["a"], id: "a", fails: false, state: "passed", body: null, hit: false, attempts: 1, concurrent: false}], edges: [], globs: [], probed: 0}' > "$T/vt.json"
  VITEST_REPORT="$T/vr.json" VITEST_TASKS="$T/vt.json" gates
  [ "$(printf '%s' "$output" | jq -r '.dashboard_tests.report')" = invalid ]
  # The same record with every field: read.
  jq -n '{v: 4, cases: [{file: "@D@/src/q.test.tsx", titles: ["a"], id: "a", fails: false, state: "passed", body: null, hit: false, attempts: 1, concurrent: false}], edges: [], globs: [], probed: 0}' > "$T/vt.json"
  VITEST_REPORT="$T/vr.json" VITEST_TASKS="$T/vt.json" gates
  [ "$(printf '%s' "$output" | jq -r '.dashboard_tests.report')" = present ]
}

@test "dashboard tests: a root that exists at base runs alone at base; its cases are recorded, a new root is {}" {
  vroot "it('x', () => { render(<QueueView />) })"
  VITEST_REPORT="$T/vr.json" gates
  [ "$(printf '%s' "$output" | jq -c '.dashboard_tests.base')" = '{"dashboard/src/q.test.tsx":{}}' ]
  [ ! -f "$T/base.calls" ]
  set_base
  printf '%s\n' "it('y', () => { render(<QueueView />) })" >> "$WORK/dashboard/src/q.test.tsx"; change
  jq -n '{v: 4, cases: [{file: "@D@/src/q.test.tsx", titles: ["x"], id: "1", fails: false, state: "failed", body: true, hit: false, attempts: 1, concurrent: false},
                        {file: "@D@/src/other.test.tsx", titles: ["z"], id: "2", fails: false, state: "failed", body: true, hit: false, attempts: 1, concurrent: false}], edges: [], globs: [], probed: 0}' > "$T/b.json"
  # A case of another file ran beside the root: no isolated base, unknown.
  VITEST_REPORT="$T/vr.json" VITEST_BASE="$T/b.json" gates
  [ "$(printf '%s' "$output" | jq -c '.dashboard_tests.base')" = '{"dashboard/src/q.test.tsx":null}' ] || { echo "$output" >&3; false; }
  jq '.cases |= map(select(.file == "@D@/src/q.test.tsx"))' "$T/b.json" > "$T/b1.json" && mv "$T/b1.json" "$T/b.json"
  VITEST_REPORT="$T/vr.json" VITEST_BASE="$T/b.json" gates
  [ "$(printf '%s' "$output" | jq -c '.dashboard_tests.base')" = '{"dashboard/src/q.test.tsx":{"[\"x\"]":"failed"}}' ]
  grep -qx 'vitest run src/q.test.tsx --config ./.arb-vt-config.mjs --reporter=default --reporter=json --outputFile.json=.arb-vitest-base.json --reporter=./.arb-vt-reporter.mjs --includeTaskLocation --retry=0 --maxConcurrency=1' "$T/base.calls"
  [ "$(sort -u "$T/base.only")" = src/q.test.tsx ]
  # A retried case is unverified; a crashed or recordless run is unknown.
  jq '.cases[0].attempts = 2' "$T/b.json" > "$T/b2.json"
  VITEST_REPORT="$T/vr.json" VITEST_BASE="$T/b2.json" gates
  [ "$(printf '%s' "$output" | jq -c '.dashboard_tests.base')" = '{"dashboard/src/q.test.tsx":{"[\"x\"]":"unverified"}}' ]
  VITEST_REPORT="$T/vr.json" VITEST_BASE="$T/b.json" VITEST_BASE_RC=2 gates
  [ "$(printf '%s' "$output" | jq -c '.dashboard_tests.base')" = '{"dashboard/src/q.test.tsx":null}' ]
  VITEST_REPORT="$T/vr.json" gates
  [ "$(printf '%s' "$output" | jq -c '.dashboard_tests.base')" = '{"dashboard/src/q.test.tsx":null}' ]
  # A root present at base that collected no case (exit 1, a valid record
  # with no case of it) is unknown, never a root new since base.
  jq '.cases = [.cases[1]]' "$T/b.json" > "$T/b3.json"
  VITEST_REPORT="$T/vr.json" VITEST_BASE="$T/b3.json" VITEST_BASE_RC=1 gates
  [ "$(printf '%s' "$output" | jq -c '.dashboard_tests.base')" = '{"dashboard/src/q.test.tsx":null}' ]
  # An expected failure (it.fails) at base reports the inverse of its
  # assertion: unverified.
  jq '.cases[0].fails = true | .cases[0].state = "passed"' "$T/b.json" > "$T/b4.json"
  VITEST_REPORT="$T/vr.json" VITEST_BASE="$T/b4.json" gates
  [ "$(printf '%s' "$output" | jq -c '.dashboard_tests.base')" = '{"dashboard/src/q.test.tsx":{"[\"x\"]":"unverified"}}' ]
  # A case Vitest's own report holds that the trusted reporter did not
  # record (or the reverse) leaves the base unknown.
  VITEST_REPORT="$T/vr.json" VITEST_BASE="$T/b.json" VITEST_BASE_JSON_DROP=1 gates
  [ "$(printf '%s' "$output" | jq -c '.dashboard_tests.base')" = '{"dashboard/src/q.test.tsx":null}' ]
}
