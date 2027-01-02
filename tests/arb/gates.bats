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
# SHELLCHECK_RC BATS_RC. GO_TEST_RC=auto (default) exits 1 when the printed
# events hold a fail. go test prints $T/head.json, or $T/base.json in a
# snapshot of base (a dir named snap-base); with -race $T/race.json or
# $T/race-base.json (go list prints $T/pkgs.head.txt, if any, outside a
# snapshot of base); a re-run (-run) prints $T/rerun<n>.json for the n-th
# re-run if it exists, else the same file. go list prints $T/list.txt. gofmt -l prints $T/gofmt.out.
setup() {
  arb_setup
  ORIG_PATH="$PATH"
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
    for a in "$@"; do p="$a"; done
    pkg="example.com/m/${p#./}"
    case " $* " in *" -run "*|*" -skip "*) case "$p" in example.com/*) ;; *)
      # A shard (a -run, or the catch-all'"'"'s -skip): the events of the
      # top-level tests its patterns select, then
      # the package result they make. GO_SHARD_TESTMAIN_FAIL_ON=<name>: the
      # shard running <name> fails in TestMain (a package failure, no test);
      # GO_SHARD_CRASH_ON=<name>: it dies (exit 2) when <name> starts;
      # GO_SHARD_TIMEOUT_ON=<name>: it times out in <name> (exit 1);
      # GO_SHARD_RC=<rc>: a shard with no failure exits <rc>;
      # GO_SHARD_PASS_OTHERS=1: it also reports every test it did not run as passed;
      # GO_SHARD_TEARDOWN_FAIL_ON=<name>: the shard running <name> passes its
      # tests, then fails outside any test (exit 1);
      # GO_SHARD_PANIC_ON=<name>: <name> fails, then the binary panics (exit
      # GO_SHARD_PANIC_RC, default 2; the message GO_SHARD_PANIC_MSG);
      # GO_SHARD_DUP_ON=<name>: <name> also runs a second time, failing (an
      # internal and an external test of one name);
      # GO_SHARD_MISROUTE=<name>: <name> is reported by every shard but its own;
      # GO_SHARD_TWICE_ON=<name>: <name> runs, and passes, twice in its shard;
      # GO_SHARD_FAILFAST=1: after a shard'"'"'s first failing test, no other
      # top-level test of that shard runs (a TestMain setting -failfast).
      ev1() { jq -nc --arg p "$pkg" --arg t "$2" --arg a "$1" "{Action: \$a, Package: \$p, Test: \$t}"; }
      out1() { jq -nc --arg p "$pkg" --arg o "$1" "{Action: \"output\", Package: \$p, Output: (\$o + \"\\n\")}"; }
      rr=""; rs=""; nx=""
      for a in "$@"; do case "$nx" in r) rr="$a" ;; s) rs="$a" ;; esac; nx=""; [ "$a" != -run ] || nx=r; [ "$a" != -skip ] || nx=s; done
      SEL="def sel: ((\$rr == \"\") or test(\$rr)) and ((\$rs == \"\") or (test(\$rs) | not));"
      [ -z "${GO_SHARD_HOOK:-}" ] || sh -c "$GO_SHARD_HOOK"
      mine() { [ -n "$1" ] && printf "%s" "$1" | jq -Re --arg rr "$rr" --arg rs "$rs" "$SEL sel" >/dev/null; }
      if mine "${GO_SHARD_TESTMAIN_FAIL_ON:-}"; then
        printf "{\"Action\":\"output\",\"Package\":\"%s\",\"Output\":\"TestMain: setup failed\\\\n\"}\n{\"Action\":\"fail\",\"Package\":\"%s\"}\n" "$pkg" "$pkg"
        exit 1
      fi
      jq -c --arg rr "$rr" --arg rs "$rs" "$SEL select(.Test != null and ((.Test | split(\"/\")[0]) | sel))" "'"$T"'/$f.json" > "$PWD/.shard.ev"
      if [ -n "${GO_SHARD_FAILFAST:-}" ]; then
        jq -cn "[inputs] as \$e | ([range(\$e | length) | select(\$e[.].Action == \"fail\")] | first) as \$i
          | if \$i == null then \$e[] else (\$e[\$i].Test | split(\"/\")[0]) as \$t
            | (\$e[:\$i + 1][]), (\$e[\$i + 1:][] | select((.Test | split(\"/\")[0]) == \$t)) end" "$PWD/.shard.ev" > "$PWD/.shard.ev2"
        mv "$PWD/.shard.ev2" "$PWD/.shard.ev"
      fi
      for x in "${GO_SHARD_CRASH_ON:-}" "${GO_SHARD_TIMEOUT_ON:-}"; do
        if mine "$x"; then
          jq -c --arg x "$x" "select((.Test | split(\"/\")[0]) != \$x)" "$PWD/.shard.ev"
          printf "{\"Action\":\"run\",\"Package\":\"%s\",\"Test\":\"%s\"}\n" "$pkg" "$x"
          [ "$x" = "${GO_SHARD_CRASH_ON:-}" ] && exit 2
          printf "{\"Action\":\"output\",\"Package\":\"%s\",\"Output\":\"panic: test timed out\\\\n\"}\n{\"Action\":\"fail\",\"Package\":\"%s\"}\n" "$pkg" "$pkg"
          exit 1
        fi
      done
      if [ -n "${GO_SHARD_MISROUTE:-}" ]; then
        if mine "$GO_SHARD_MISROUTE"; then
          jq -c --arg x "$GO_SHARD_MISROUTE" "select((.Test | split(\"/\")[0]) != \$x)" "$PWD/.shard.ev" > "$PWD/.shard.ev2"
          mv "$PWD/.shard.ev2" "$PWD/.shard.ev"
        else ev1 run "$GO_SHARD_MISROUTE" >> "$PWD/.shard.ev"; ev1 pass "$GO_SHARD_MISROUTE" >> "$PWD/.shard.ev"; fi
      fi
      if mine "${GO_SHARD_DUP_ON:-}"; then ev1 run "$GO_SHARD_DUP_ON"; ev1 fail "$GO_SHARD_DUP_ON"; fi
      if mine "${GO_SHARD_TWICE_ON:-}"; then ev1 run "$GO_SHARD_TWICE_ON"; ev1 pass "$GO_SHARD_TWICE_ON"; fi
      if mine "${GO_SHARD_PANIC_ON:-}"; then
        jq -c --arg x "$GO_SHARD_PANIC_ON" "if .Test == \$x and .Action == \"pass\" then .Action = \"fail\" else . end" "$PWD/.shard.ev"
        out1 "${GO_SHARD_PANIC_MSG:-panic: boom}"; printf "{\"Action\":\"fail\",\"Package\":\"%s\"}\n" "$pkg"; exit "${GO_SHARD_PANIC_RC:-2}"
      fi
      cat "$PWD/.shard.ev"
      if mine "${GO_SHARD_TEARDOWN_FAIL_ON:-}"; then
        out1 "FAIL: TestMain teardown"; printf "{\"Action\":\"fail\",\"Package\":\"%s\"}\n" "$pkg"; exit 1
      fi
      if mine "${GO_SHARD_DUP_ON:-}"; then printf "{\"Action\":\"fail\",\"Package\":\"%s\"}\n" "$pkg"; exit 1; fi
      [ -z "${GO_SHARD_PASS_OTHERS:-}" ] ||
        jq -c --arg rr "$rr" --arg rs "$rs" "$SEL select(.Test != null and ((.Test | split(\"/\")[0]) | sel | not)) | .Action = \"pass\"" "'"$T"'/$f.json"
      if grep -q "\"Action\":\"fail\"" "$PWD/.shard.ev"; then printf "{\"Action\":\"fail\",\"Package\":\"%s\"}\n" "$pkg"; exit "${GO_SHARD_FAIL_RC:-1}"; fi
      printf "{\"Action\":\"pass\",\"Package\":\"%s\"}\n" "$pkg"; exit "${GO_SHARD_RC:-0}" ;;
    esac ;; esac
    case " $* " in *" -run "*)
      n=$(( $(cat "'"$T"'/rerun.n" 2>/dev/null || echo 0) + 1 )); echo "$n" > "'"$T"'/rerun.n"
      # A runaway re-run loop (past 70; go-tests and race make at most 60): kill the
      # gates.sh this stub runs under (it traps TERM).
      if [ "$n" -gt 70 ]; then
        q=$PPID
        while [ "$q" -gt 1 ]; do
          case "$(tr "\0" " " < /proc/$q/cmdline)" in *lib/gates.sh*) kill -KILL "$q"; break ;; esac
          q=$(awk "{ print \$4 }" /proc/$q/stat)
        done
        exit 1
      fi
      if [ -n "${GO_RERUN_PASS_ANY:-}" ]; then
        for a in "$@"; do p="$a"; done
        printf "{\"Action\":\"pass\",\"Package\":\"%s\",\"Test\":\"TestA\"}\n{\"Action\":\"pass\",\"Package\":\"%s\"}\n" "$p" "$p"; exit 0
      fi
      [ -z "${GO_DIRTY:-}" ] || { [ ! -e "$PWD/.dirty" ] || echo dirty >> "'"$T"'/dirty.log"; : > "$PWD/.dirty"; }
      [ ! -f "'"$T"'/rerun$n.json" ] || f="rerun$n"
      if [ -n "${GO_RERUN_RC:-}" ]; then cat "'"$T"'/$f.json"; exit "$GO_RERUN_RC"; fi ;;
    *) [ "$f" != head ] || [ -z "${GO_HEAD_HOOK:-}" ] || sh -c "$GO_HEAD_HOOK"
       [ "$f" != base ] || [ -z "${GO_BASE_HOOK:-}" ] || sh -c "$GO_BASE_HOOK"
       [ -z "${GO_DIRTY:-}" ] || : > "$PWD/.dirty" ;; esac
    f="'"$T"'/$f.json"; cat "$f"
    if [ "$GO_TEST_RC" = auto ]; then grep -q "\"Action\":\"fail\"" "$f" && exit 1; exit 0; fi
    exit "$GO_TEST_RC" ;;
  list) [ "$GO_LIST_RC" = 0 ] || exit "$GO_LIST_RC"
        case "$*" in *TestGoFiles*)
          # The race build'"'"'s test files, as go would pick them on linux/amd64:
          # not _ or . files, no other GOOS/GOARCH suffix, no //go:build ignore;
          # framed as the template asks: "<n> <m>", the names, ARB-END.
          # GO_LIST_FILES: these names instead; GO_LIST_COUNT: this count line
          # instead; GO_LIST_NO_END=1: no end marker (all exit 0).
          for a in "$@"; do d="$a"; done
          if [ -n "${GO_LIST_FILES:-}" ]; then printf "%s\n" $GO_LIST_FILES > "$PWD/.golist"
          else
            : > "$PWD/.golist"
            for f in "$d"/*_test.go; do
              b="${f##*/}"
              case "$b" in [._]*|*_windows_test.go|*_darwin_test.go|*_arm64_test.go) continue ;; esac
              [ -e "$f" ] || [ -L "$f" ] || continue
              ! grep -qx "//go:build ignore" "$f" 2>/dev/null || continue
              printf "%s\n" "$b" >> "$PWD/.golist"
            done
          fi
          printf "%s\n" "${GO_LIST_COUNT:-$(wc -l < "$PWD/.golist" | tr -d " ") 0}"
          # GO_LIST_FILES_RC: a failing go list, after a partial answer.
          [ "${GO_LIST_FILES_RC:-0}" = 0 ] || { head -n 1 "$PWD/.golist"; exit "$GO_LIST_FILES_RC"; }
          cat "$PWD/.golist"
          [ -n "${GO_LIST_NO_END:-}" ] || echo ARB-END
          rm -f "$PWD/.golist" ;;
          *Deps*) cat "'"$T"'/list.txt" ;;
          *) case "$PWD" in *snap-base*) cat "'"$T"'/pkgs.txt" ;;
               *) if [ -f "'"$T"'/pkgs.head.txt" ]; then cat "'"$T"'/pkgs.head.txt"; else cat "'"$T"'/pkgs.txt"; fi ;; esac ;; esac ;;
esac'
  stub gofmt '[ -z "${GOFMT_HOOK:-}" ] || sh -c "$GOFMT_HOOK"; cat "'"$T"'/gofmt.out"'
  stub npx 'exit "$NPX_RC"'
  stub npm '[ "$1" = ci ] && mkdir -p node_modules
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
  ph="$(approve_plan "$T/plan.md" "$BASE" "$(jq -nc --argjson sc "$SCOPE" --argjson roots "$ROOTS" --arg e "$ENTRY" \
    '{scope_paths:$sc, root_tests:$roots, entry_point:(if $e == "" then null else $e end)}')")"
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

# reruns: the argv of each isolated re-run (go test ... -run ...), one per line.
reruns() { calls go | grep '^test' | grep -- ' -run ' || true; }
nflaky() { j '.flaky | length'; }
head_fail() { { ev domain/thing TestA fail; ev domain/thing TestRoot pass; ev domain/thing - fail; } > "$1"; }
# stub_rerun_pass_any: every re-run passes TestA in the package it names.
stub_rerun_pass_any() { GO_RERUN_PASS_ANY=1; export GO_RERUN_PASS_ANY; }
# rerun_fail <n>: a valid re-run of TestA alone that fails.
rerun_fail() { { ev domain/thing TestA run; ev domain/thing TestA fail; ev domain/thing - fail; } > "$T/rerun$1.json"; }
rerun_pass() { { ev domain/thing TestA pass; ev domain/thing - pass; } > "$T/rerun$1.json"; }

@test "go-tests: a new failure that passes when re-run alone is flaky, not new (0063)" {
  touch_go
  head_fail "$T/head.json"
  rerun_pass 1
  gates . --only go-tests
  [ "$(gs go-tests)" = pass ]
  [ "$(j '.new_failures | length')" = 0 ]
  [ "$(j '.flaky | join(",")')" = "example.com/m/domain/thing TestA" ]
  [[ "$(gd go-tests)" == *"1 flaky"*TestA* ]]
  [ "$(reruns | wc -l)" = 1 ]
}

@test "go-tests: a re-run whose package fails outside its passing test earns nothing, not even the test (TestMain)" {
  touch_go
  head_fail "$T/head.json"
  for n in 1 2 3; do { ev domain/thing TestA pass; ev domain/thing - fail; } > "$T/rerun$n.json"; done
  gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(j '.new_failures | join(",")')" = "example.com/m/domain/thing TestA,example.com/m/domain/thing (package)" ]
  [ "$(nflaky)" = 0 ]
}

@test "go-tests: a package that passed a re-run keeps its failure while a test in it is still new" {
  touch_go
  { ev domain/thing TestA fail; ev domain/thing 'Test$(x)' fail; ev domain/thing TestRoot pass; ev domain/thing - fail; } > "$T/head.json"
  rerun_pass 1
  gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(j '.new_failures | join(",")')" = 'example.com/m/domain/thing Test$(x),example.com/m/domain/thing (package)' ]
}

@test "go-tests: at most ten tests are re-run; the rest stay new" {
  touch_go
  : > "$T/pkgs.txt"; : > "$T/head.json"; : > "$T/rerun1.json"
  for i in 01 02 03 04 05 06 07 08 09 10 11; do
    printf 'example.com/m/p%s\n' "$i" >> "$T/pkgs.txt"
    { ev "p$i" TestA fail; ev "p$i" - fail; } >> "$T/head.json"
    { ev "p$i" TestA pass; ev "p$i" - pass; } >> "$T/base.json"
  done
  printf 'example.com/m/domain/thing\n' >> "$T/pkgs.txt"
  { ev domain/thing TestA pass; ev domain/thing TestRoot pass; ev domain/thing - pass; } >> "$T/head.json"
  stub_rerun_pass_any
  gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(reruns | wc -l)" = 10 ]
  [ "$(nflaky)" = 10 ]
  [ "$(j '.new_failures | join(",")')" = "example.com/m/p11 TestA,example.com/m/p11 (package)" ]
}

@test "go-tests: a new failure is re-run three times alone, and counts only if it fails every time" {
  touch_go
  head_fail "$T/head.json"
  rerun_fail 1; rerun_fail 2; rerun_fail 3
  gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(j '.new_failures | join(",")')" = "example.com/m/domain/thing TestA,example.com/m/domain/thing (package)" ]
  [ "$(nflaky)" = 0 ]
  [ "$(reruns | wc -l)" = 3 ]
  reruns | while IFS= read -r l; do
    [[ " $l " == *" -count=1 "* ]]
    [[ " $l " == *" -run ^(TestA)\$ "* ]]
    [[ " $l " == *" example.com/m/domain/thing "* ]]
    [[ " $l " != *" -race "* ]]
  done
}

@test "go-tests: a pass on the third re-run is enough to be flaky" {
  touch_go
  head_fail "$T/head.json"
  rerun_fail 1; rerun_fail 2; rerun_pass 3
  gates . --only go-tests
  [ "$(gs go-tests)" = pass ]
  [ "$(nflaky)" = 1 ]
}

@test "go-tests: a re-run that reports no result for the test is not a pass" {
  touch_go
  head_fail "$T/head.json"
  for n in 1 2 3; do { ev domain/thing TestOther pass; ev domain/thing - pass; } > "$T/rerun$n.json"; done
  gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(nflaky)" = 0 ]
}

@test "go-tests: a re-run passing only the parent does not clear a failing subtest" {
  touch_go
  { pass_all; ev domain/thing TestA/sub pass; } > "$T/base.json"
  { ev domain/thing TestA/sub fail; ev domain/thing TestA fail; ev domain/thing TestRoot pass; ev domain/thing - fail; } > "$T/head.json"
  for n in 1 2 3; do { ev domain/thing TestA/sub fail; ev domain/thing TestA pass; ev domain/thing - fail; } > "$T/rerun$n.json"; done
  gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [[ "$(j '.new_failures | join(",")')" == *"TestA/sub"* ]]
  # The package failed with no failing top-level test: no evidence at all.
  [ "$(nflaky)" = 0 ]
  reruns | head -n 1 | grep -q -- ' -run ^(TestA)\$ '
}

@test "go-tests: a new subtest under a parent already failing in the baseline is re-run through its parent" {
  touch_go
  { ev domain/thing TestA/a fail; ev domain/thing TestA/b pass; ev domain/thing TestA fail; ev domain/thing TestRoot pass; ev domain/thing - fail; } > "$T/base.json"
  { ev domain/thing TestA/a fail; ev domain/thing TestA/b fail; ev domain/thing TestA fail; ev domain/thing TestRoot pass; ev domain/thing - fail; } > "$T/head.json"
  { ev domain/thing TestA/a fail; ev domain/thing TestA/b pass; ev domain/thing TestA fail; ev domain/thing - fail; } > "$T/rerun1.json"
  gates . --only go-tests
  [ "$(gs go-tests)" = pass ]
  [ "$(j '.flaky | join(",")')" = "example.com/m/domain/thing TestA/b" ]
  reruns | head -n 1 | grep -q -- ' -run ^(TestA)\$ '
}

@test "go-tests: a skip in a re-run is not a pass, for a test or its package" {
  touch_go
  head_fail "$T/head.json"
  for n in 1 2 3; do { ev domain/thing TestA skip; ev domain/thing - skip; } > "$T/rerun$n.json"; done
  gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(nflaky)" = 0 ]
  rm -f "$T"/rerun*.json "$T/rerun.n"
  # A skipped package is not a complete run: nothing in it is evidence.
  for n in 1 2 3; do { ev domain/thing TestA pass; ev domain/thing - skip; } > "$T/rerun$n.json"; done
  gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(nflaky)" = 0 ]
}

@test "go-tests: with the semaphore on, a failure that never passes is re-run exactly three times" {
  touch_go
  head_fail "$T/head.json"
  # Bounded: the stub kills a runaway re-run loop (see setup).
  ARB_TEST_SEM_LIMIT=2 gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(reruns | wc -l)" = 3 ]
  [ "$(find "$(evidence)/logs" -name 'go-test.rerun.*.json' | wc -l)" = 3 ]
}

@test "go-tests: a test named (package) cannot stand in for its package's pass" {
  touch_go
  head_fail "$T/head.json"
  for n in 1 2 3; do { ev domain/thing TestA pass; ev domain/thing '(package)' pass; ev domain/thing - fail; } > "$T/rerun$n.json"; done
  gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(j '.new_failures | index("example.com/m/domain/thing (package)") != null')" = true ]
}

@test "go-tests: a re-run with no package result is no evidence" {
  touch_go
  head_fail "$T/head.json"
  for n in 1 2 3; do ev domain/thing TestA pass > "$T/rerun$n.json"; done
  gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(nflaky)" = 0 ]
}

@test "go-tests: a re-run whose exit status contradicts its results is no evidence" {
  touch_go
  head_fail "$T/head.json"
  rerun_pass 1; rerun_pass 2; rerun_pass 3
  GO_RERUN_RC=1 gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(nflaky)" = 0 ]
}

@test "go-tests: a re-run with a test that started and never finished is no evidence" {
  touch_go
  head_fail "$T/head.json"
  for n in 1 2 3; do { ev domain/thing TestA/z run; ev domain/thing TestA pass; ev domain/thing - fail; } > "$T/rerun$n.json"; done
  gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(nflaky)" = 0 ]
}

@test "go-tests: a skipped test in a complete re-run is not a pass" {
  touch_go
  head_fail "$T/head.json"
  for n in 1 2 3; do { ev domain/thing TestA skip; ev domain/thing - pass; } > "$T/rerun$n.json"; done
  gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(nflaky)" = 0 ]
}

@test "go-tests: re-runs go on until the package passes too, not only the test" {
  touch_go
  head_fail "$T/head.json"
  { ev domain/thing TestA pass; ev domain/thing - fail; } > "$T/rerun1.json"
  rerun_pass 2
  gates . --only go-tests
  [ "$(gs go-tests)" = pass ]
  [ "$(reruns | wc -l)" = 2 ]
}

@test "go-tests: one test's re-run is no evidence for another test" {
  touch_go
  { ev domain/thing TestA fail; ev domain/thing TestRoot fail; ev domain/thing - fail; } > "$T/head.json"
  { ev domain/thing TestA pass; ev domain/thing TestRoot pass; ev domain/thing - pass; } > "$T/rerun1.json"
  gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(nflaky)" = 0 ]
  [ "$(j '.new_failures | index("example.com/m/domain/thing TestRoot") != null')" = true ]
}

@test "go-tests: a package's pass in one test's re-run does not stop another test's re-runs" {
  touch_go
  { ev domain/thing TestA fail; ev domain/thing TestRoot fail; ev domain/thing - fail; } > "$T/head.json"
  rerun_pass 1
  { ev domain/thing TestRoot pass; ev domain/thing - fail; } > "$T/rerun2.json"
  { ev domain/thing TestRoot pass; ev domain/thing - fail; } > "$T/rerun3.json"
  { ev domain/thing TestRoot pass; ev domain/thing - fail; } > "$T/rerun4.json"
  gates . --only go-tests
  [ "$(reruns | wc -l)" = 4 ]
  # TestA is flaky; TestRoot's re-runs failed outside it (no evidence), so it and the package stay new.
  [ "$(j '.flaky | join(",")')" = "example.com/m/domain/thing TestA" ]
  [ "$(j '.new_failures | join(",")')" = "example.com/m/domain/thing TestRoot,example.com/m/domain/thing (package)" ]
}

@test "go-tests: a re-run whose package passes with a failing test in it is no evidence" {
  touch_go
  head_fail "$T/head.json"
  for n in 1 2 3; do { ev domain/thing TestA/sub fail; ev domain/thing TestA pass; ev domain/thing - pass; } > "$T/rerun$n.json"; done
  GO_RERUN_RC=0 gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(nflaky)" = 0 ]
}

@test "go-tests: a re-run with a test run twice, or two results for one test, is no evidence" {
  touch_go
  head_fail "$T/head.json"
  for n in 1 2 3; do { ev domain/thing TestA run; ev domain/thing TestA pass; ev domain/thing TestA run; ev domain/thing - pass; } > "$T/rerun$n.json"; done
  GO_RERUN_RC=0 gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(nflaky)" = 0 ]
  rm -f "$T"/rerun*.json "$T/rerun.n"
  for n in 1 2 3; do { ev domain/thing TestA run; ev domain/thing TestA run; ev domain/thing TestA pass; ev domain/thing - pass; } > "$T/rerun$n.json"; done
  GO_RERUN_RC=0 gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(nflaky)" = 0 ]
  rm -f "$T"/rerun*.json "$T/rerun.n"
  for n in 1 2 3; do { ev domain/thing TestA pass; ev domain/thing TestA fail; ev domain/thing - pass; } > "$T/rerun$n.json"; done
  GO_RERUN_RC=0 gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(nflaky)" = 0 ]
  rm -f "$T"/rerun*.json "$T/rerun.n"
  for n in 1 2 3; do { ev domain/thing TestA pass; ev domain/thing - pass; ev domain/thing - pass; } > "$T/rerun$n.json"; done
  GO_RERUN_RC=0 gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(nflaky)" = 0 ]
}

@test "go-tests: a re-run with any event of another test is no evidence" {
  touch_go
  head_fail "$T/head.json"
  for n in 1 2 3; do { ev domain/thing TestA run; ev domain/thing TestRoot pause; ev domain/thing TestA pass; ev domain/thing - pass; } > "$T/rerun$n.json"; done
  GO_RERUN_RC=0 gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(nflaky)" = 0 ]
}

@test "go-tests: a re-run out of order is no evidence: a run after its result, a result after the package's" {
  touch_go
  head_fail "$T/head.json"
  for n in 1 2 3; do { ev domain/thing TestA pass; ev domain/thing TestA run; ev domain/thing - pass; } > "$T/rerun$n.json"; done
  GO_RERUN_RC=0 gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(nflaky)" = 0 ]
  rm -f "$T"/rerun*.json "$T/rerun.n"
  for n in 1 2 3; do { ev domain/thing - pass; ev domain/thing TestA pass; } > "$T/rerun$n.json"; done
  GO_RERUN_RC=0 gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(nflaky)" = 0 ]
}

@test "go-tests: a package pass counts only from a run in which the target test passed" {
  touch_go
  head_fail "$T/head.json"
  { ev domain/thing TestA pass; ev domain/thing - fail; } > "$T/rerun1.json"
  ev domain/thing - pass > "$T/rerun2.json"
  { ev domain/thing TestA skip; ev domain/thing - pass; } > "$T/rerun3.json"
  gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(j '.new_failures | join(",")')" = "example.com/m/domain/thing TestA,example.com/m/domain/thing (package)" ]
}

@test "go-tests: a re-run without the target's own result is no evidence, nor a subtest event after it" {
  touch_go
  { ev domain/thing TestA/sub pass; ev domain/thing TestA fail; ev domain/thing TestRoot pass; ev domain/thing - fail; } > "$T/base.json"
  { ev domain/thing TestA/sub fail; ev domain/thing TestA fail; ev domain/thing TestRoot pass; ev domain/thing - fail; } > "$T/head.json"
  for n in 1 2 3; do { ev domain/thing TestA/sub run; ev domain/thing TestA/sub pass; ev domain/thing - pass; } > "$T/rerun$n.json"; done
  GO_RERUN_RC=0 gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(nflaky)" = 0 ]
  rm -f "$T"/rerun*.json "$T/rerun.n"
  for n in 1 2 3; do { ev domain/thing TestA run; ev domain/thing TestA pass; ev domain/thing TestA/sub pass; ev domain/thing - pass; } > "$T/rerun$n.json"; done
  GO_RERUN_RC=0 gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(nflaky)" = 0 ]
}

@test "go-tests: package events other than one leading start, output and the result make a re-run no evidence" {
  touch_go
  head_fail "$T/head.json"
  for n in 1 2 3; do { ev domain/thing - start; ev domain/thing TestA run; ev domain/thing TestA pass; ev domain/thing - start; ev domain/thing - pass; } > "$T/rerun$n.json"; done
  GO_RERUN_RC=0 gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(nflaky)" = 0 ]
  rm -f "$T"/rerun*.json "$T/rerun.n"
  for n in 1 2 3; do { ev domain/thing TestA run; ev domain/thing - run; ev domain/thing TestA pass; ev domain/thing - pass; } > "$T/rerun$n.json"; done
  GO_RERUN_RC=0 gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(nflaky)" = 0 ]
}

@test "go-tests: a real go test -json run with parallel subtests and attr events is evidence" {
  touch_go
  head_fail "$T/head.json"
  { ev domain/thing - start; ev domain/thing TestA run; ev domain/thing TestA output; ev domain/thing TestA attr
    ev domain/thing TestA/sub run; ev domain/thing TestA/sub pause; ev domain/thing TestA/sub2 run; ev domain/thing TestA/sub2 pause
    ev domain/thing TestA/sub cont; ev domain/thing TestA/sub output; ev domain/thing TestA/sub pass
    ev domain/thing TestA/sub2 cont; ev domain/thing TestA/sub2 pass; ev domain/thing TestA output; ev domain/thing TestA pass
    ev domain/thing - output; ev domain/thing - pass; } > "$T/rerun1.json"
  GO_RERUN_RC=0 gates . --only go-tests
  [ "$(gs go-tests)" = pass ]
  [ "$(j '.flaky | join(",")')" = "example.com/m/domain/thing TestA" ]
}

@test "go-tests: a named test's failure detail still notes the flaky tests" {
  touch_go
  { ev domain/thing TestA fail; ev domain/thing TestRoot pass; ev domain/thing TestN skip; ev domain/thing - fail; } > "$T/head.json"
  rerun_pass 1
  gates '.named_tests = ["TestN"]' --only go-tests
  [ "$(gs go-tests)" = fail ]
  [[ "$(gd go-tests)" == *"named test(s) did not pass"*"1 flaky"*TestA* ]]
}

@test "go-tests: a re-run with a malformed or non-JSON line is no evidence" {
  touch_go
  head_fail "$T/head.json"
  for n in 1 2 3; do { ev domain/thing TestA pass; echo '{"Package":"example.com/m/domain/thing","Action":"pass","Test":7}'; } > "$T/rerun$n.json"; done
  GO_RERUN_RC=0 gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(nflaky)" = 0 ]
  rm -f "$T"/rerun*.json "$T/rerun.n"
  for n in 1 2 3; do { ev domain/thing TestA pass; echo 'not json'; ev domain/thing - pass; } > "$T/rerun$n.json"; done
  GO_RERUN_RC=0 gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(nflaky)" = 0 ]
  # A truncated or empty action is not an action.
  for a in pas un ''; do
    rm -f "$T"/rerun*.json "$T/rerun.n"
    for n in 1 2 3; do { ev domain/thing TestA run; ev domain/thing TestA "$a"; ev domain/thing TestA pass; ev domain/thing - pass; } > "$T/rerun$n.json"; done
    GO_RERUN_RC=0 gates . --only go-tests
    [ "$(gs go-tests)" = fail ]
    [ "$(nflaky)" = 0 ]
  done
  # An action go test never emits, or one that is not a string.
  rm -f "$T"/rerun*.json "$T/rerun.n"
  for n in 1 2 3; do { ev domain/thing TestA bogus; ev domain/thing TestA pass; ev domain/thing - pass; } > "$T/rerun$n.json"; done
  GO_RERUN_RC=0 gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(nflaky)" = 0 ]
  rm -f "$T"/rerun*.json "$T/rerun.n"
  for n in 1 2 3; do { ev domain/thing TestA pass; echo '{"Package":"example.com/m/domain/thing","Action":["pass"]}'; ev domain/thing - pass; } > "$T/rerun$n.json"; done
  GO_RERUN_RC=0 gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(nflaky)" = 0 ]
}

@test "go-tests: a re-run that reports another package is no evidence" {
  touch_go
  head_fail "$T/head.json"
  for n in 1 2 3; do { ev domain/thing TestA pass; ev domain/thing - pass; ev adapter/x - pass; } > "$T/rerun$n.json"; done
  GO_RERUN_RC=0 gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(nflaky)" = 0 ]
  # Even an event that is not a result.
  rm -f "$T"/rerun*.json "$T/rerun.n"
  for n in 1 2 3; do { ev domain/thing TestA pass; ev adapter/x - output; ev domain/thing - pass; } > "$T/rerun$n.json"; done
  GO_RERUN_RC=0 gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(nflaky)" = 0 ]
}

@test "go-tests: a package skipped in the baseline keeps its failure" {
  touch_go
  { ev domain/thing TestA pass; ev domain/thing TestRoot pass; ev domain/thing - skip; } > "$T/base.json"
  head_fail "$T/head.json"
  rerun_pass 1
  gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(j '.new_failures | join(",")')" = "example.com/m/domain/thing (package)" ]
}

@test "race: a package that go list does not name at HEAD is not re-run" {
  touch_go
  printf 'example.com/m/domain/other\n' > "$T/pkgs.head.txt"
  head_fail "$T/race.json"
  rerun_pass 1
  gates . --only race
  [ "$(gs race)" = fail ]
  [ "$(reruns | wc -l)" = 0 ]
}

@test "go-tests: every re-run gets a fresh snapshot of HEAD" {
  touch_go
  head_fail "$T/head.json"
  GO_DIRTY=1 gates . --only go-tests
  [ "$(reruns | wc -l)" = 3 ]
  [ ! -e "$T/dirty.log" ]
}

@test "race: the first re-run does not see what the race suite wrote" {
  touch_go
  head_fail "$T/race.json"
  GO_DIRTY=1 gates . --only race
  [ "$(reruns | wc -l)" = 3 ]
  [ ! -e "$T/dirty.log" ]
}

@test "go-tests: each failing test is re-run on its own" {
  touch_go
  { ev domain/thing TestA fail; ev domain/thing TestRoot fail; ev domain/thing - fail; } > "$T/head.json"
  gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(reruns | grep -c -- ' -run ^(TestA)\$ ')" = 3 ]
  [ "$(reruns | grep -c -- ' -run ^(TestRoot)\$ ')" = 3 ]
  [ "$(reruns | wc -l)" = 6 ]
}

@test "go-tests: an import path that is a go package pattern is not re-run" {
  touch_go
  printf 'example.com/m/domain/thing\nexample.com/m/a...z\n' > "$T/pkgs.txt"
  { pass_all; ev a...z TestA pass; ev a...z - pass; } > "$T/base.json"
  { pass_all; ev a...z TestA fail; ev a...z - fail; } > "$T/head.json"
  gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(reruns | wc -l)" = 0 ]
}

@test "go-tests: only a test that passed in the baseline is re-run; a new or skipped test stays new" {
  touch_go
  { pass_all; ev domain/thing TestS skip; } > "$T/base.json"
  { pass_all; ev domain/thing TestNew fail; ev domain/thing TestS fail; ev domain/thing - fail; } > "$T/head.json"
  { ev domain/thing TestNew pass; ev domain/thing TestS pass; ev domain/thing - pass; } > "$T/rerun1.json"
  gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(reruns | wc -l)" = 0 ]
  [ "$(nflaky)" = 0 ]
}

@test "go-tests: a subtest new since the baseline is not cleared by its eligible parent's re-run" {
  touch_go
  { ev domain/thing TestA/new fail; ev domain/thing TestA fail; ev domain/thing TestRoot pass; ev domain/thing - fail; } > "$T/head.json"
  { ev domain/thing TestA/new pass; ev domain/thing TestA pass; ev domain/thing - pass; } > "$T/rerun1.json"
  gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(j '.new_failures | join(",")')" = "example.com/m/domain/thing TestA/new,example.com/m/domain/thing (package)" ]
}

@test "go-tests: a package that fails with no failing test is never re-run" {
  touch_go
  { pass_all; ev adapter/x - fail; } > "$T/head.json"
  gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(reruns | wc -l)" = 0 ]
}

@test "go-tests: a package's failure is cleared only when every new test failure in it is flaky" {
  touch_go
  { ev domain/thing TestA fail; ev domain/thing TestRoot fail; ev domain/thing - fail; } > "$T/head.json"
  rerun_pass 1
  gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(j '.new_failures | join(",")')" = "example.com/m/domain/thing TestRoot,example.com/m/domain/thing (package)" ]
  [ "$(j '.flaky | join(",")')" = "example.com/m/domain/thing TestA" ]
}

@test "go-tests: a test name that is not a Go identifier, or a package not in the module, is not re-run" {
  touch_go
  # Each passed in the baseline, so only the guard under test keeps it from a re-run.
  { pass_all; ev domain/thing 'Test$(x)' pass; ev adapter/x TestB pass; ev adapter/x - pass; ev other.org/q TestC pass; ev other.org/q - pass; } \
    | sed 's|example.com/m/other.org|other.org|' > "$T/base.json"
  { pass_all; ev domain/thing 'Test$(x)' fail; ev domain/thing - fail; } > "$T/head.json"
  gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(reruns | wc -l)" = 0 ]
  { pass_all; ev adapter/x TestB fail; ev adapter/x - fail; } > "$T/head.json"
  gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(reruns | wc -l)" = 0 ]
  # In the expected list, but not under the module path.
  printf 'example.com/m/domain/thing\nother.org/q\n' > "$T/pkgs.txt"
  { pass_all; ev other.org/q TestC fail; ev other.org/q - fail; } | sed 's|example.com/m/other.org|other.org|' > "$T/head.json"
  gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(reruns | wc -l)" = 0 ]
}

@test "go-tests: incomplete results still fail, with no re-run" {
  touch_go
  { ev domain/thing TestA run; ev domain/thing TestRoot fail; } > "$T/head.json"
  gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
  [ "$(reruns | wc -l)" = 0 ]
}

@test "go-tests: a re-run that needs the semaphore and cannot get it leaves the failure new" {
  touch_go
  head_fail "$T/head.json"
  rerun_pass 1
  mkdir -p "$T/sem"
  GO_HEAD_HOOK='chmod a-w "$ARB_TEST_SEM"' ARB_TEST_SEM_LIMIT=1 gates . --only go-tests
  chmod u+w "$T/sem"
  [ "$(gs go-tests)" = fail ]
  [ "$(reruns | wc -l)" = 0 ]
  [ "$(nflaky)" = 0 ]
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

# record_go_args: from now on every go call is also logged to $T/goargs, one
# line per call: the snapshot it ran in (base or head), then each argument,
# tab-separated (so an argument holding a space stays one argument).
record_go_args() {
  mv "$T/stubs/go" "$T/stubs/go.real"
  cat > "$T/stubs/go" <<EOS
#!/bin/sh
case "\$PWD" in *snap-base*) w=base ;; *) w=head ;; esac
# One write per call: race shards call go at once.
l="\$(printf '%s' "\$w"; for a in "\$@"; do printf '\t%s' "\$a"; done)"
printf '%s\n' "\$l" >> "$T/goargs"
exec "$T/stubs/go.real" "\$@"
EOS
  chmod +x "$T/stubs/go"
}
# go_test_kinds: one line per go test call: <snapshot> <race|plain> <suite|rerun>
# <timeouts>, where <timeouts> lists every time limit given, in either
# spelling (-timeout X or -timeout=X), joined by "|".
go_test_kinds() {
  awk -F '\t' '$2 == "test" {
    r = "plain"; k = "suite"; t = ""
    for (i = 3; i <= NF; i++) {
      if ($i == "-race") r = "race"
      if ($i == "-run") k = "rerun"
      if ($i == "-timeout") { t = t (t == "" ? "" : "|") $(i + 1); i++ }
      else if (index($i, "-timeout=") == 1) t = t (t == "" ? "" : "|") substr($i, 10)
    }
    print $1, r, k, t }' "$T/goargs"
}
# timeouts_ok <race-limit> <other-limit>: every go test call gave exactly one
# time limit, the race one with -race and the other one without; and the base
# was raced, the head was raced, a race failure was re-run, and an ordinary
# suite ran at the base and at the head.
timeouts_ok() {
  local kinds; kinds="$(go_test_kinds)"
  printf '%s\n' "$kinds" | awk -v r="$1" -v o="$2" '
    { want = ($2 == "race") ? r : o; if ($4 != want) { print "bad limit: " $0; bad = 1 } }
    END { exit bad }' >&2 || return 1
  for k in "base race suite" "head race suite" "head race rerun" "base plain suite" "head plain suite"; do
    printf '%s\n' "$kinds" | grep -q "^$k " || { echo "no $k run" >&2; return 1; }
  done
}

@test "race: every -race run uses ARB_RACE_TEST_TIMEOUT, every other go test run ARB_GO_TEST_TIMEOUT" {
  touch_go
  head_fail "$T/race.json"
  rerun_pass 1
  [ ! -e "$T/trusted/baselines/$BASE.json" ]
  export ARB_GO_TEST_TIMEOUT=11m ARB_RACE_TEST_TIMEOUT=7m
  record_go_args
  run --separate-stderr bash -c 'printf "%s" "$1" | sh "$2" "${@:3}"' _ "$(snap)" \
    "$BATS_TEST_DIRNAME/../../scripts/arb/lib/gates.sh" --init-key init --slice-key slice --shared-gate "$SHARED"
  [ "$status" -eq 0 ]
  [ "$(jq -r '.race.covered | join(",")' "$T/trusted/baselines/$BASE.json")" = ./domain/thing ]
  [ "$(reruns | grep -c -- ' -race ')" -ge 1 ]
  timeouts_ok 7m 11m
}

@test "race: a package directory with spaces is one argument and can add no flag" {
  local d="domain/thing -timeout 0"
  mkdir -p "$WORK/$d"
  printf 'package thing\n' > "$WORK/$d/x.go"
  change
  record_go_args
  export ARB_RACE_TEST_TIMEOUT=7m
  gates . --only race
  [ -n "$(go_test_kinds | grep ' race ')" ]
  [ -z "$(go_test_kinds | grep ' race ' | grep -v ' 7m$')" ]
  grep -qF "$(printf '\t./%s' "$d")" "$T/goargs"
}

@test "race: ARB_RACE_TEST_TIMEOUT defaults to 120m" {
  touch_go
  head_fail "$T/race.json"
  rerun_pass 1
  unset ARB_GO_TEST_TIMEOUT ARB_RACE_TEST_TIMEOUT
  record_go_args
  run --separate-stderr bash -c 'printf "%s" "$1" | sh "$2" "${@:3}"' _ "$(snap)" "$BATS_TEST_DIRNAME/../../scripts/arb/lib/gates.sh" --init-key init --slice-key slice --shared-gate "$SHARED"
  [ "$status" -eq 0 ]
  timeouts_ok 120m 30m
}

@test "race: a partial timeout override keeps the other limit's default" {
  touch_go
  head_fail "$T/race.json"
  rerun_pass 1
  record_go_args
  # Only the ordinary limit is set: race runs still default to 120m.
  unset ARB_GO_TEST_TIMEOUT ARB_RACE_TEST_TIMEOUT
  export ARB_GO_TEST_TIMEOUT=11m
  gates
  [ "$status" -eq 0 ]
  timeouts_ok 120m 11m
  # Only the race limit is set: ordinary runs still default to 30m.
  rm -f "$T/trusted/baselines/$BASE.json" "$T/goargs" "$T/rerun.n"
  unset ARB_GO_TEST_TIMEOUT ARB_RACE_TEST_TIMEOUT
  export ARB_RACE_TEST_TIMEOUT=7m
  gates
  [ "$status" -eq 0 ]
  timeouts_ok 7m 30m
}

@test "race: boundary race limits reach every -race run unchanged" {
  touch_go
  head_fail "$T/race.json"
  rerun_pass 1
  record_go_args
  local v
  for v in 0 1h30m 1000h; do
    rm -f "$T/trusted/baselines/$BASE.json" "$T/goargs" "$T/rerun.n"
    unset ARB_GO_TEST_TIMEOUT ARB_RACE_TEST_TIMEOUT
    export ARB_RACE_TEST_TIMEOUT="$v"
    gates
    [ "$status" -eq 0 ]
    timeouts_ok "$v" 30m
  done
}

@test "race: missing go fails the race gate, never passes" {
  touch_go
  rm "$T/stubs/go"
  gates . --only race
  [ "$(gs race)" = fail ]
  [[ "$(gd race)" == *"not found"* ]]
}

@test "limits: a rejected value is printed as given, backslashes and all" {
  touch_go
  export ARB_RACE_TEST_TIMEOUT='1m\c'
  gates . --only format
  [ "$status" -eq 2 ]
  [[ "$stderr" == *'ARB_RACE_TEST_TIMEOUT is not a Go duration: 1m\c'* ]]
}

@test "limits: a valid duration is accepted" {
  touch_go
  local var v
  for var in ARB_GO_TEST_TIMEOUT ARB_RACE_TEST_TIMEOUT; do
    for v in 0 30m 1h30m 1.5h .5s 1.s 100µs 100us 1000h 999h59m60s 1.123456789s; do
      unset ARB_GO_TEST_TIMEOUT ARB_RACE_TEST_TIMEOUT
      export "$var=$v"
      gates . --only format
      [ "$status" -ne 2 ] || { echo "$var=$v rejected: $stderr" >&2; return 1; }
    done
  done
}

@test "limits: a fraction counts toward the 1000h bound, exactly" {
  touch_go
  local var
  for var in ARB_GO_TEST_TIMEOUT ARB_RACE_TEST_TIMEOUT; do
    unset ARB_GO_TEST_TIMEOUT ARB_RACE_TEST_TIMEOUT
    export "$var=999h59m59.5s500ms"
    gates . --only format
    [ "$status" -ne 2 ]
    export "$var=999h59m59.5s501ms"
    gates . --only format
    [ "$status" -eq 2 ]
    export "$var=999.9999999999h"
    gates . --only format
    [ "$status" -eq 2 ]
    # A fraction of a unit is truncated to whole nanoseconds, as Go does.
    export "$var=1000h0.5ns"
    gates . --only format
    [ "$status" -ne 2 ]
  done
}

@test "limits: anything else exits 2 before any gate runs" {
  touch_go
  local var v
  for var in ARB_GO_TEST_TIMEOUT ARB_RACE_TEST_TIMEOUT; do
    for v in '' 30 -1m +1m 1.1234567890s 1000h1ns 1001h 1d m '1m ' ' 1m' 1e3s; do
      unset ARB_GO_TEST_TIMEOUT ARB_RACE_TEST_TIMEOUT
      export "$var=$v"
      : > "$T/stub.log"
      # stderr straight to a file: $stderr would lose a trailing space.
      run bash -c 'printf "%s" "$1" | sh "$2" "${@:3}" 2> "$0"' "$T/err" "$(snap)" "$LIB/gates.sh" \
        --init-key init --slice-key slice --shared-gate "$SHARED"
      [ "$status" -eq 2 ] || { echo "$var='$v' accepted (exit $status)" >&2; return 1; }
      grep -qxF "gates: $var is not a Go duration: $v" "$T/err" || { echo "$var='$v': $(cat "$T/err")" >&2; return 1; }
      [ -z "$(calls go)" ] || { echo "$var='$v': go ran" >&2; return 1; }
    done
  done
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

@test "race: a new race failure that passes when re-run alone under -race is flaky (0063)" {
  touch_go
  head_fail "$T/race.json"
  rerun_pass 1
  gates . --only race
  [ "$(gs race)" = pass ]
  [ "$(j '.flaky | join(",")')" = "example.com/m/domain/thing TestA (race)" ]
  reruns | head -n 1 | grep -q -- ' -race '
}

@test "race: a race failure that fails every re-run is new" {
  touch_go
  head_fail "$T/race.json"
  rerun_fail 1; rerun_fail 2; rerun_fail 3
  gates . --only race
  [ "$(gs race)" = fail ]
  [ "$(reruns | wc -l)" = 3 ]
  [ "$(reruns | grep -c -- ' -race ')" = 3 ]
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
  [ "$(calls npx | tr '\n' ';')" = "tsc --noEmit;vitest run;" ]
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

# Synthetic credential-shaped values, assembled at run time so this file holds
# none: fx <n> is FIXTURE-SYNTHETIC-<n>; akia is an AWS-shaped key id.
fx() { printf 'FIXTURE-%s-%s' SYNTHETIC "$1"; }
akia() { printf 'AKIA%s' ABCDEFGHIJKLMNOP; }

# target_line <file> <text>: a commit on the target (main, branch tgt) adding
# <text>; the target's tip becomes the init base.
target_line() {
  git -C "$WORK" checkout -q -b tgt "$BASE"
  mkdir -p "$(dirname "$WORK/$1")"
  printf '%s\n' "$2" > "$WORK/$1"; change "target fixture"
  set_base
  git -C "$WORK" checkout -q arb/x
}

# log_line <text>: this run's go test log prints <text>.
log_line() {
  { pass_all; jq -nc --arg o "$1" '{Action:"output", Package:"example.com/m/domain/thing", Output:($o + "\n")}'; } > "$T/head.json"
}

@test "secrets: a merge of the target charges none of the target's lines to the branch" {
  touch_go
  target_line adapter/x/fixture.txt "token = \"$(fx 0001)\""
  git -C "$WORK" merge -q --no-edit tgt
  gates
  [ "$(gs secrets)" = pass ]
}

@test "secrets: a credential a merge adds itself still fails" {
  touch_go
  target_line adapter/x/fixture.txt 'nothing here'
  git -C "$WORK" merge -q --no-commit tgt
  akia > "$WORK/adapter/x/aws.txt"
  git -C "$WORK" add -A; git -C "$WORK" commit -q --no-edit
  gates
  [ "$(gs secrets)" = fail ]
  [[ "$(gd secrets)" == *aws.txt* ]]
}

@test "secrets: a branch-side credential carried through a merge is still caught" {
  target_line adapter/x/fixture.txt 'nothing here'
  akia > "$WORK/adapter/x/aws.txt"; change
  git -C "$WORK" merge -q --no-edit tgt
  gates
  [ "$(gs secrets)" = fail ]
  [[ "$(gd secrets)" == *aws.txt* ]]
}

@test "secrets: a merge keeping a credential the target deleted fails" {
  git -C "$WORK" checkout -q -b tgt "$BASE"
  akia > "$WORK/adapter/x/old.txt"; change "old key"
  git -C "$WORK" checkout -q arb/x; git -C "$WORK" merge -q --ff-only tgt
  set_base
  git -C "$WORK" checkout -q tgt; git -C "$WORK" rm -q adapter/x/old.txt; change "drop key"
  set_base
  git -C "$WORK" checkout -q arb/x
  touch_go
  git -C "$WORK" merge -q --no-commit tgt || true
  git -C "$WORK" checkout HEAD -- adapter/x/old.txt
  git -C "$WORK" commit -q --no-edit
  gates
  [ "$(gs secrets)" = fail ]
  [[ "$(gd secrets)" == *old.txt* ]]
}

@test "secrets: an added line reading '++ ...' is still scanned" {
  printf '++ token = "%s"\n' "$(fx 0009)" > "$WORK/adapter/x/plus.txt"; change
  gates
  [ "$(gs secrets)" = fail ]
  [[ "$(gd secrets)" == *plus.txt* ]]
}

@test "secrets: a log value that is a whole value of the target's tree is not a leak; others are" {
  target_line adapter/x/fixture.txt "const u = \"https://h/#token=$(fx 0001)\""
  git -C "$WORK" merge -q --no-edit tgt
  touch_go
  log_line "redacted #token=$(fx 0001) sk-test-$(printf 'q%.0s' $(seq 1 30))"
  gates
  [ "$(gs secrets)" = fail ]
  log_line "redacted #token=$(fx 0001)"
  gates
  [ "$(gs secrets)" = pass ]
}

@test "secrets: a log value that only begins like a target fixture fails" {
  target_line adapter/x/fixture.txt "token = \"$(fx 0003)\""
  git -C "$WORK" merge -q --no-edit tgt
  for sep in '!' '&' '\' ',' ' ' '"'; do
    log_line "token=$(fx 0003)${sep}more-of-a-real-password"
    gates
    [ "$(gs secrets)" = fail ]
    [[ "$(gd secrets)" == *log* ]]
  done
  # A shell trace (set -x) prints a password with an apostrophe as adjacent
  # quoted segments: the first closing quote does not end it.
  { pass_all; printf '%s\n' "+ password='$(fx 0003)'\\''rest-of-a-real-password'"; } > "$T/head.json"
  gates
  [ "$(gs secrets)" = fail ]
  # An echoed make recipe: the shell assigns the comma and what follows too.
  { pass_all; printf '%s\n' "export password='$(fx 0003)',rest-of-a-real-password"; } > "$T/head.json"
  gates
  [ "$(gs secrets)" = fail ]
  log_line "export password='$(fx 0003)',rest-of-a-real-password"
  gates
  [ "$(gs secrets)" = fail ]
  # A logger printing password='%s' with an apostrophe and a space inside.
  { pass_all; printf '%s\n' "password='$(fx 0003)' rest-of-a-real-password'"; } > "$T/head.json"
  gates
  [ "$(gs secrets)" = fail ]
  log_line "password='$(fx 0003)' rest-of-a-real-password'"
  gates
  [ "$(gs secrets)" = fail ]
  log_line "password='$(fx 0003)'"
  gates
  [ "$(gs secrets)" = pass ]
}

@test "secrets: a private key marker in the target's tree never excuses one in a log" {
  target_line adapter/x/k.txt "$(printf -- '-----BEGIN RSA %s KEY-----' PRIVATE)"
  git -C "$WORK" merge -q --no-edit tgt
  log_line "$(printf -- '-----BEGIN RSA %s KEY-----' PRIVATE) MIIEdifferentkeybody"
  gates
  [ "$(gs secrets)" = fail ]
  [[ "$(gd secrets)" == *log* ]]
}

@test "secrets: a known value next to an unknown one on a log line still fails" {
  target_line adapter/x/ids.txt "id $(akia) here"
  git -C "$WORK" merge -q --no-edit tgt
  log_line "$(akia) ghp_$(printf 'a%.0s' $(seq 1 36))"
  gates
  [ "$(gs secrets)" = fail ]
}

@test "secrets: a commit line is charged even when its value is in the target's tree, whatever the file is named" {
  target_line adapter/x/fixture.txt "token = \"$(fx 0001)\""
  git -C "$WORK" merge -q --no-edit tgt
  printf 'password = "%s"\n' "$(fx 0001)" > "$WORK/log:copy.txt"; change
  log_line "redacted #token=$(fx 0001)"
  gates
  [ "$(gs secrets)" = fail ]
  [[ "$(gd secrets)" == *copy.txt* ]]
}

@test "secrets: only the target's tree vouches for a log value, never the branch's" {
  printf 'const v = "%s"\n' "$(fx 0002)" > "$WORK/adapter/x/v.txt"; change
  log_line "redacted #token=$(fx 0002)"
  gates
  [ "$(gs secrets)" = fail ]
  [[ "$(gd secrets)" == *log* ]]
}

@test "secrets: a failing scanner fails the gate" {
  touch_go
  stub perl 'exit 3'
  gates . --only secrets
  [ "$(gs secrets)" = fail ]
  [[ "$(gd secrets)" == *scan* ]]
}

@test "secrets: a quoted log value is whole only up to its own closing quote" {
  target_line adapter/x/fixture.txt "token = \"$(fx 0004)\""
  git -C "$WORK" merge -q --no-edit tgt
  log_line "token=\"$(fx 0004),more-of-a-real-password\""
  gates
  [ "$(gs secrets)" = fail ]
  log_line "token='$(fx 0004)' printed"
  gates
  [ "$(gs secrets)" = fail ]
  log_line "token='$(fx 0004)'"
  gates
  [ "$(gs secrets)" = pass ]
}

@test "secrets: a binary blob replaced by text is scanned" {
  printf 'bin\000ary\n' > "$WORK/adapter/x/blob.dat"; change "binary"
  set_base
  akia > "$WORK/adapter/x/blob.dat"; change
  gates
  [ "$(gs secrets)" = fail ]
  [[ "$(gd secrets)" == *blob.dat* ]]
}

@test "secrets: a merge excuses a private key only when the whole file is the target's" {
  pem() { printf -- '-----BEGIN RSA %s KEY-----\n%s\n' PRIVATE "$1"; }
  git -C "$WORK" checkout -q -b tgt "$BASE"
  pem MIIEbodyfromthetarget > "$WORK/adapter/x/k.pem"; change "target key fixture"
  set_base
  git -C "$WORK" checkout -q arb/x
  touch_go
  git -C "$WORK" merge -q --no-edit tgt
  gates
  [ "$(gs secrets)" = pass ]
  git -C "$WORK" reset -q --hard HEAD^
  git -C "$WORK" merge -q --no-commit tgt
  pem MIIEadifferentkeybody > "$WORK/adapter/x/k.pem"
  git -C "$WORK" add -A; git -C "$WORK" commit -q --no-edit
  gates
  [ "$(gs secrets)" = fail ]
  [[ "$(gd secrets)" == *k.pem* ]]
}

@test "secrets: an earlier merge is not charged for a line the target deletes later" {
  git -C "$WORK" checkout -q -b tgt "$BASE"
  akia > "$WORK/adapter/x/old.txt"; change "old key"
  set_base
  git -C "$WORK" checkout -q arb/x; git -C "$WORK" merge -q --ff-only tgt
  git -C "$WORK" checkout -q -b sib
  printf 'x\n' > "$WORK/adapter/x/sib.txt"; change "sibling"
  git -C "$WORK" checkout -q arb/x
  touch_go
  git -C "$WORK" merge -q --no-ff --no-edit sib
  git -C "$WORK" checkout -q tgt; git -C "$WORK" rm -q adapter/x/old.txt; change "drop key"
  set_base
  git -C "$WORK" checkout -q arb/x
  git -C "$WORK" merge -q --no-edit tgt
  gates
  [ "$(gs secrets)" = pass ]
}

@test "secrets: a merge of a target fixture under a path with a space is excused" {
  touch_go
  target_line "adapter/x/a b/fixture.txt" "token = \"$(fx 0001)\""
  git -C "$WORK" merge -q --no-edit tgt
  gates
  [ "$(gs secrets)" = pass ]
}

@test "secrets: a target fixture the branch deletes still vouches for its log line" {
  target_line adapter/x/fixture.txt "token = \"$(fx 0005)\""
  git -C "$WORK" merge -q --no-edit tgt
  git -C "$WORK" rm -q adapter/x/fixture.txt; change
  log_line "redacted #token=$(fx 0005)"
  gates
  [ "$(gs secrets)" = pass ]
}

@test "secrets: a JSON credential field a test prints is seen through go test's escaping" {
  touch_go
  log_line "{\"token\":\"$(fx 0099)\"}"
  gates
  [ "$(gs secrets)" = fail ]
  [[ "$(gd secrets)" == *log* ]]
}

@test "secrets: a quoted password containing ( is not taken for a call" {
  printf 'password = "%s(rest"\n' "$(fx 0010)" > "$WORK/adapter/x/pw.txt"; change
  gates
  [ "$(gs secrets)" = fail ]
  [[ "$(gd secrets)" == *pw.txt* ]]
}

@test "secrets: a key body changed under an unchanged header fails, in a commit or a merge" {
  pem() { printf -- '-----BEGIN RSA %s KEY-----\n%s\n' PRIVATE "$1"; }
  pem MIIEbodyfromthetarget > "$WORK/adapter/x/k.pem"; change "key fixture"
  set_base
  pem MIIEadifferentkeybody > "$WORK/adapter/x/k.pem"; change
  gates
  [ "$(gs secrets)" = fail ]
  [[ "$(gd secrets)" == *k.pem* ]]
  git -C "$WORK" reset -q --hard "$BASE"
  target_line adapter/x/other.txt 'nothing here'
  touch_go
  git -C "$WORK" merge -q --no-commit tgt
  pem MIIEadifferentkeybody > "$WORK/adapter/x/k.pem"
  git -C "$WORK" add -A; git -C "$WORK" commit -q --no-edit
  gates
  [ "$(gs secrets)" = fail ]
  [[ "$(gd secrets)" == *k.pem* ]]
}

@test "secrets: a failure sifting the findings fails the gate" {
  akia > "$WORK/adapter/x/aws.txt"; change
  stub awk 'case "$*" in *"tv[\$0] = 1"*) exit 2 ;; esac; exec "'"$T"'/bin/awk" "$@"'
  gates . --only secrets
  [ "$(gs secrets)" = fail ]
  [[ "$(gd secrets)" == *sift* ]]
}

# name_events <test name>: go test -json events running subtest <name>.
name_events() {
  pass_all
  jq -nc --arg t "$1" '{Action:"run", Package:"example.com/m/domain/thing", Test:$t}'
  jq -nc --arg t "$1" '{Action:"output", Package:"example.com/m/domain/thing", Test:$t, Output:("=== RUN   " + $t + "\n")}'
  jq -nc --arg t "$1" '{Action:"pass", Package:"example.com/m/domain/thing", Test:$t}'
}

@test "secrets: a test name the target's baseline recorded, complete, is the target's" {
  target_line adapter/x/fixture.txt "const u = \"https://h/#token=$(fx 0001)\""
  git -C "$WORK" merge -q --no-edit tgt
  name_events "TestX/https://h/#token=$(fx 0001)/user" > "$T/base.json"
  name_events "TestX/https://h/#token=$(fx 0001)/user" > "$T/head.json"
  gates
  [ "$(gs secrets)" = pass ]
}

@test "secrets: a recorded test name in a re-run's log is the target's too" {
  target_line adapter/x/fixture.txt "const u = \"https://h/#token=$(fx 0001)\""
  git -C "$WORK" merge -q --no-edit tgt
  local n="TestX/https://h/#token=$(fx 0001)/user"
  { name_events "$n"; ev domain/thing TestX pass; } > "$T/base.json"
  { name_events "$n"; ev domain/thing TestX fail; ev domain/thing - fail; } > "$T/head.json"
  { jq -nc --arg t "$n" '{Action:"run", Package:"example.com/m/domain/thing", Test:$t}'
    jq -nc --arg t "$n" '{Action:"output", Package:"example.com/m/domain/thing", Test:$t, Output:("=== RUN   " + $t + "\n")}'
    jq -nc --arg t "$n" '{Action:"pass", Package:"example.com/m/domain/thing", Test:$t}'
    ev domain/thing TestX pass; ev domain/thing - pass; } > "$T/rerun1.json"
  gates
  [ "$(j '.flaky | join(",")')" = "example.com/m/domain/thing TestX" ]
  [ "$(gs secrets)" = pass ]
}

@test "secrets: a test name the baseline lacks is charged, even with a trusted prefix" {
  target_line adapter/x/fixture.txt "const u = \"https://h/#token=$(fx 0001)\""
  git -C "$WORK" merge -q --no-edit tgt
  name_events "TestX/https://h/#token=$(fx 0001)/user" > "$T/base.json"
  name_events "TestX/https://h/#token=$(fx 0001)/freshcomponentvalue" > "$T/head.json"
  gates
  [ "$(gs secrets)" = fail ]
  name_events "TestX/https://h/#token=$(fx 0097)/user" > "$T/head.json"
  gates
  [ "$(gs secrets)" = fail ]
  log_line "plain output token=$(fx 0001)/more-of-a-secret"
  gates
  [ "$(gs secrets)" = fail ]
}

@test "secrets: a standalone JSON log line is scanned as printed" {
  touch_go
  { pass_all; printf '{"token":"%s"}\n' "$(fx 0096)"; } > "$T/head.json"
  gates
  [ "$(gs secrets)" = fail ]
  [[ "$(gd secrets)" == *log* ]]
}

@test "secrets: a plain or JSON log line with backslashes is scanned as printed" {
  touch_go
  { pass_all; printf 'C:\\token=%s\n' "$(fx 0098)"; } > "$T/head.json"
  gates
  [ "$(gs secrets)" = fail ]
  log_line "C:\\token=$(fx 0098)"
  gates
  [ "$(gs secrets)" = fail ]
}

@test "secrets: a merge keeping a key body the target rotated fails" {
  pem() { printf -- '-----BEGIN RSA %s KEY-----\n%s\n' PRIVATE "$1"; }
  git -C "$WORK" checkout -q -b tgt "$BASE"
  pem MIIEbodyfromthetarget > "$WORK/adapter/x/k.pem"; change "key fixture"
  set_base
  git -C "$WORK" checkout -q arb/x; git -C "$WORK" merge -q --ff-only tgt
  git -C "$WORK" checkout -q tgt
  pem MIIErotatedbythetarget > "$WORK/adapter/x/k.pem"; change "rotate"
  set_base
  git -C "$WORK" checkout -q arb/x
  touch_go
  git -C "$WORK" merge -q --no-commit tgt || true
  git -C "$WORK" checkout HEAD -- adapter/x/k.pem
  git -C "$WORK" commit -q --no-edit
  gates
  [ "$(gs secrets)" = fail ]
  [[ "$(gd secrets)" == *k.pem* ]]
}

@test "secrets: a shell test's JSON with an Action field is scanned as printed" {
  printf '%s\n' 'v="FIXTURE-$(printf SYNTHETIC)-0095"' \
    'printf "{\"Action\":\"output\",\"Test\":\"x\",\"token\":\"%s\"}\n" "$v"' > "$WORK/samples/s/y_test.sh"; change
  gates
  [ "$(gs secrets)" = fail ]
  [[ "$(gd secrets)" == *sh-tests.log* ]]
}

@test "secrets: an assignment running past a recorded test name is charged" {
  name_events "TestX/password=" > "$T/base.json"
  { pass_all
    jq -nc --arg o "=== RUN   TestX/password= $(fx 0094)" '{Action:"output", Package:"example.com/m/domain/thing", Test:"TestX/password=", Output:$o}'
  } > "$T/head.json"
  touch_go
  gates
  [ "$(gs secrets)" = fail ]
}

@test "secrets: a test name with a control character is never the target's" {
  n="$(printf 'TestX/token=%s\tz' "$(fx 0093)")"
  name_events "$n" > "$T/base.json"
  name_events "$n" > "$T/head.json"
  touch_go
  gates
  [ "$(gs secrets)" = fail ]
}

@test "secrets: a test name the target's race baseline recorded is the target's" {
  target_line adapter/x/fixture.txt "const u = \"https://h/#token=$(fx 0001)\""
  git -C "$WORK" merge -q --no-edit tgt
  touch_go
  mkdir -p "$T/trusted/baselines"
  jq -nc --arg b "$BASE" --arg n "TestX/https://h/#token=$(fx 0001)/race" \
    '{version:1, sha:$b, os:"linux", packages:{"example.com/m/domain/thing":"pass"},
      tests:{"example.com/m/domain/thing":{TestA:"pass", TestRoot:"pass"}},
      race:{covered:[], packages:{}, tests:{"example.com/m/domain/thing":{($n):"pass"}}}}' > "$T/trusted/baselines/$BASE.json"
  name_events "TestX/https://h/#token=$(fx 0001)/race" > "$T/head.json"
  gates . --only go-tests,secrets
  [ -n "$(find "$T/trusted/evidence" -name go-test.json)" ]
  [ "$(gs go-tests)" = pass ]
  [ "$(gs secrets)" = pass ]
}

@test "secrets: a JSON field is judged as printed: even an exact target fixture after a quote is charged" {
  target_line adapter/x/fixture.txt "token = \"$(fx 0001)\""
  git -C "$WORK" merge -q --no-edit tgt
  touch_go
  { pass_all; printf '{"token":"%s"}\n' "$(fx 0001)"; } > "$T/head.json"
  gates
  [ "$(gs secrets)" = fail ]
  log_line "{\"token\":\"$(fx 0001)\"}"
  gates
  [ "$(gs secrets)" = fail ]
}

@test "secrets: an escaped quote inside a JSON value does not end it" {
  target_line adapter/x/fixture.txt "token = \"$(fx 0001)\""
  git -C "$WORK" merge -q --no-edit tgt
  touch_go
  { pass_all; printf '{"token":"%s\\",rest-of-a-real-password","token":"%s"}\n' "$(fx 0001)" "$(fx 0001)"; } > "$T/head.json"
  gates
  [ "$(gs secrets)" = fail ]
}

@test "secrets: a go test Output fragment without its newline is not the end of a value" {
  target_line adapter/x/fixture.txt "token = \"$(fx 0001)\""
  git -C "$WORK" merge -q --no-edit tgt
  touch_go
  { pass_all
    jq -nc --arg o "token=$(fx 0001)" '{Action:"output", Package:"example.com/m/domain/thing", Output:$o}'
    jq -nc '{Action:"output", Package:"example.com/m/domain/thing", Output:"rest-of-a-real-password\n"}'
  } > "$T/head.json"
  gates
  [ "$(gs secrets)" = fail ]
  log_line "token=$(fx 0001)"
  gates
  [ "$(gs secrets)" = pass ]
  # A quoted fixture or a recorded name at a fragment end is not excused either.
  { pass_all
    jq -nc --arg o "+ password='$(fx 0001)'" '{Action:"output", Package:"example.com/m/domain/thing", Output:$o}'
    jq -nc '{Action:"output", Package:"example.com/m/domain/thing", Output:"\\'"''"'rest-of-a-real-password'"'"'\n"}'
  } > "$T/head.json"
  gates
  [ "$(gs secrets)" = fail ]
}

@test "secrets: a recorded test name in an Output fragment without its newline is not excused" {
  target_line adapter/x/fixture.txt "const u = \"https://h/#token=$(fx 0001)\""
  git -C "$WORK" merge -q --no-edit tgt
  touch_go
  name_events "TestX/https://h/#token=$(fx 0001)/user" > "$T/base.json"
  { name_events "TestX/https://h/#token=$(fx 0001)/user"
    jq -nc --arg o "=== RUN   TestX/https://h/#token=$(fx 0001)/user" '{Action:"output", Package:"example.com/m/domain/thing", Output:$o}'
  } > "$T/head.json"
  gates
  [ "$(gs secrets)" = fail ]
  name_events "TestX/https://h/#token=$(fx 0001)/user" > "$T/head.json"
  gates
  [ "$(gs secrets)" = pass ]
}

@test "secrets: a recorded name in another test's header, or a header that goes on, is not excused" {
  target_line adapter/x/fixture.txt "const u = \"https://h/#token=$(fx 0001)\""
  git -C "$WORK" merge -q --no-edit tgt
  touch_go
  name_events "TestX/https://h/#token=$(fx 0001)" > "$T/base.json"
  # Printed by another test: the header name is not the event's test.
  { name_events "TestX/https://h/#token=$(fx 0001)"
    jq -nc --arg o "=== RUN   TestX/https://h/#token=$(fx 0001) rest-of-a-real-token"$'\n' '{Action:"output", Package:"example.com/m/domain/thing", Test:"TestOther", Output:$o}'
  } > "$T/head.json"
  gates
  [ "$(gs secrets)" = fail ]
  # Printed with no test at all.
  { name_events "TestX/https://h/#token=$(fx 0001)"
    jq -nc --arg o "=== RUN   TestX/https://h/#token=$(fx 0001) rest-of-a-real-token"$'\n' '{Action:"output", Package:"example.com/m/domain/thing", Output:$o}'
  } > "$T/head.json"
  gates
  [ "$(gs secrets)" = fail ]
  # The event's own test, but the header line goes on past the name.
  { name_events "TestX/https://h/#token=$(fx 0001)"
    jq -nc --arg t "TestX/https://h/#token=$(fx 0001)" --arg o "=== RUN   TestX/https://h/#token=$(fx 0001) rest-of-a-real-token"$'\n' '{Action:"output", Package:"example.com/m/domain/thing", Test:$t, Output:$o}'
  } > "$T/head.json"
  gates
  [ "$(gs secrets)" = fail ]
  # A result header with its duration is still the test's own.
  { name_events "TestX/https://h/#token=$(fx 0001)"
    jq -nc --arg t "TestX/https://h/#token=$(fx 0001)" --arg o "    --- PASS: TestX/https://h/#token=$(fx 0001) (0.00s)"$'\n' '{Action:"output", Package:"example.com/m/domain/thing", Test:$t, Output:$o}'
  } > "$T/head.json"
  gates
  [ "$(gs secrets)" = pass ]
}

@test "secrets: a recorded name in a complete header another test printed is not excused" {
  target_line adapter/x/fixture.txt "const u = \"https://h/#token=$(fx 0001)\""
  git -C "$WORK" merge -q --no-edit tgt
  touch_go
  name_events "TestX/https://h/#token=$(fx 0001)/user" > "$T/base.json"
  # Only the name could excuse this value, and it is not that test's name.
  { name_events "TestX/https://h/#token=$(fx 0001)/user"
    jq -nc --arg o "=== RUN   TestX/https://h/#token=$(fx 0001)/user"$'\n' '{Action:"output", Package:"example.com/m/domain/thing", Test:"TestOther", Output:$o}'
  } > "$T/head.json"
  gates
  [ "$(gs secrets)" = fail ]
  name_events "TestX/https://h/#token=$(fx 0001)/user" > "$T/head.json"
  gates
  [ "$(gs secrets)" = pass ]
}

@test "secrets: a JSON key repeated to hide an earlier credential still fails" {
  target_line adapter/x/fixture.txt "token = \"$(fx 0001)\""
  git -C "$WORK" merge -q --no-edit tgt
  touch_go
  dup="{\"token\":\"$(fx 0092)\",\"token\":\"$(fx 0001)\"}"
  { pass_all; printf '%s\n' "$dup"; } > "$T/head.json"
  gates
  [ "$(gs secrets)" = fail ]
  log_line "$dup"
  gates
  [ "$(gs secrets)" = fail ]
  dup="{\"token\":\"$(fx 0001),rest-of-a-real-password\",\"token\":\"$(fx 0001)\"}"
  { pass_all; printf '%s\n' "$dup"; } > "$T/head.json"
  gates
  [ "$(gs secrets)" = fail ]
  log_line "$dup"
  gates
  [ "$(gs secrets)" = fail ]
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

# --- Race shards: a large package's race run, split by test name

# shard_fixture <n>: domain/thing's many_test.go declares Test01..Test<n>
# (and $SHARD_DECL); every one of them, thing_test.go's TestA and TestRoot,
# and $SHARD_EVENTS's names, has run and pass events at base and head. That
# becomes the base, and HEAD then touches the package. With at least 4
# declared tests the package runs in 3 shards: up to two -run shards and the
# -skip catch-all.
shard_fixture() {
  local i
  { printf 'package thing\n\nimport "testing"\n\n'
    for i in $(seq -w 1 "$1"); do printf 'func Test%s(t *testing.T) {}\n' "$i"; done
    for i in ${SHARD_DECL:-}; do printf 'func %s(t *testing.T) {}\n' "$i"; done; } > "$WORK/domain/thing/many_test.go"
  change
  set_base
  { for i in $(seq -w 1 "$1" | sed 's/^/Test/') TestA TestRoot ${SHARD_EVENTS:-}; do
      ev domain/thing "$i" run; ev domain/thing "$i" pass
    done
    ev domain/thing - pass; } > "$T/race.json"
  cp "$T/race.json" "$T/race-base.json"
  touch_go
  export ARB_RACE_SHARD_MIN_TESTS=4 ARB_RACE_SHARDS=3
}
# declare_test <name>...: the head's many_test.go also declares these tests.
declare_test() {
  local i
  for i in "$@"; do printf 'func %s(t *testing.T) {}\n' "$i" >> "$WORK/domain/thing/many_test.go"; done
  change
}
# declared <n>: shard_fixture's declared names, sorted.
declared() { { seq -w 1 "$1" | sed 's/^/Test/'; echo TestA; echo TestRoot; } | LC_ALL=C sort; }
# shard_args <base|head> <-run|-skip>: the pattern of each shard run there
# with that flag (a -run on an import path is a re-run, not a shard), one per line.
shard_args() {
  awk -F '\t' -v w="$1" -v f="$2" '$1 == w && $2 == "test" {
    c = ($NF ~ /^example\.com\//); r = ""
    for (i = 3; i <= NF; i++) if ($i == f) r = $(i + 1)
    if (r != "" && !c) print r }' "$T/goargs"
}
shard_runs() { shard_args "$1" -run; }
# pat_names: the names of the ^(A|B|...)$ patterns on stdin, one per line.
pat_names() { sed -e 's/^\^(//' -e 's/)\$$//' | tr '|' '\n' | grep -v '^$' || true; }
# shard_sets <base|head>: each -run shard's names, sorted and space-separated,
# one shard per line, the lines sorted.
shard_sets() {
  shard_runs "$1" | while IFS= read -r l; do
    printf '%s\n' "$l" | pat_names | LC_ALL=C sort | tr '\n' ' '; echo
  done | LC_ALL=C sort
}
# shard_names <base|head>: every name a -run shard names (twice if in two).
shard_names() { shard_runs "$1" | pat_names | LC_ALL=C sort; }
# passes <name>: how many pass events of <name> the head's race log holds.
passes() { jq -s --arg t "$1" '[.[] | select(.Action == "pass" and .Test == $t)] | length' "$(evidence)/logs/race.json"; }
# out <pkg> <test|-> <text>: one go test -json output event (a line of <text>).
out() {
  if [ "$2" = - ]; then jq -nc --arg p "example.com/m/$1" --arg o "$3" '{Action:"output", Package:$p, Output:($o + "\n")}'
  else jq -nc --arg p "example.com/m/$1" --arg t "$2" --arg o "$3" '{Action:"output", Package:$p, Test:$t, Output:($o + "\n")}'; fi
}

@test "race shards: a large package runs as -run shards and one -skip catch-all, from its declared names; nothing is listed" {
  shard_fixture 12
  record_go_args
  export ARB_RACE_TEST_TIMEOUT=7m
  gates . --only race
  [ "$(gs race)" = pass ]
  [[ "$(gd race)" == *"./domain/thing in "*" shards"* ]]
  for w in base head; do
    n="$(shard_runs "$w" | wc -l)"
    [ "$n" -ge 1 ] && [ "$n" -le 2 ]
    [ "$(shard_args "$w" -skip | wc -l)" = 1 ]
    # The catch-all skips exactly the -run shards' names; no name is in two.
    [ "$(shard_args "$w" -skip | pat_names | LC_ALL=C sort)" = "$(shard_names "$w")" ]
    [ -z "$(shard_names "$w" | uniq -d)" ]
  done
  ! grep -q '	-list	' "$T/goargs" || false
  for t in $(declared 12); do [ "$(passes "$t")" = 1 ]; done
  # Every shard run is -race, with the race limit, and names the one package.
  [ -z "$(go_test_kinds | grep ' race ' | grep -v ' 7m$')" ]
  [ -z "$(awk -F '\t' '$2 == "test" && (/\t-run\t/ || /\t-skip\t/) && $NF != "./domain/thing"' "$T/goargs")" ]
  # The merged results have the unsharded shape.
  BL="$T/trusted/baselines/$BASE.json"
  [ "$(jq -r '.race.packages["example.com/m/domain/thing"]' "$BL")" = pass ]
  [ "$(jq -r '.race.tests["example.com/m/domain/thing"] | to_entries | map(select(.value == "pass")) | length' "$BL")" = 14 ]
  [ "$(jq -r '.race.covered | join(",")' "$BL")" = ./domain/thing ]
}

@test "race shards: a test goes to its shard by a hash of its name, so a new test moves no other" {
  shard_fixture 12
  record_go_args
  gates . --only race
  [ "$(gs race)" = pass ]
  shard_sets head > "$T/before"
  # Test06a sorts mid-list: by position, every later test would move.
  { ev domain/thing Test06a run; ev domain/thing Test06a pass; cat "$T/race.json"; } > "$T/race.new"
  mv "$T/race.new" "$T/race.json"
  declare_test Test06a
  : > "$T/goargs"
  gates . --only race
  [ "$(gs race)" = pass ]
  [ "$(passes Test06a)" = 1 ]
  [ "$(shard_sets head | sed 's/Test06a //' | grep -v '^$' | sort)" = "$(grep -v '^$' "$T/before" | sort)" ]
}

@test "race shards: a declared test its shard never reports fails the gate, at the base and at the head" {
  SHARD_DECL=TestGhost shard_fixture 12
  gates . --only race
  [ "$(gs race)" = fail ]
  [[ "$(gd race)" == *"could not record the race baseline"*TestGhost* ]]
  # A baseline recorded without it: the head still expects it.
  { ev domain/thing TestGhost run; ev domain/thing TestGhost pass; cat "$T/race-base.json"; } > "$T/race-base.new"
  mv "$T/race-base.new" "$T/race-base.json"
  gates . --only race
  [ "$(gs race)" = fail ]
  [[ "$(gd race)" == *incomplete*TestGhost* ]]
}

@test "race shards: a name declared twice (an internal and an external test) runs the package unsharded" {
  printf 'package thing_test\n\nimport "testing"\n\nfunc Test03(t *testing.T) {}\n' > "$WORK/domain/thing/ext_test.go"
  shard_fixture 12
  for f in race race-base; do
    { ev domain/thing Test03 run; ev domain/thing Test03 pass; cat "$T/$f.json"; } > "$T/$f.new"
    mv "$T/$f.new" "$T/$f.json"
  done
  record_go_args
  gates . --only race
  [ "$(gs race)" = pass ]
  for w in base head; do
    [ -z "$(shard_runs "$w")" ]
    [ -z "$(shard_args "$w" -skip)" ]
  done
}

# unsharded_by <file> <content> <name>...: shard_fixture 12, with <file> (in
# domain/thing) holding <content> and every <name> run at base and head; the
# race gate passes, and no run of the package is a shard.
unsharded_by() {
  printf '%s' "$2" > "$WORK/domain/thing/$1"
  SHARD_EVENTS="${*:3}" shard_fixture 12
  record_go_args
  gates . --only race
  [ "$(gs race)" = pass ]
  for w in base head; do
    [ -z "$(shard_runs "$w")" ]
    [ -z "$(shard_args "$w" -skip)" ]
  done
  [ "$(passes Test05)" = 1 ]
}

@test "race shards: a test declared in a form the source scan does not read runs the package unsharded" {
  unsharded_by odd_test.go "$(printf 'package thing\n\nimport "testing"\n\nfunc TestOdd(\n\tt *testing.T,\n) {\n}\n')" TestOdd
  [ "$(passes TestOdd)" = 1 ]
}

@test "race shards: a non-ASCII test name runs the package unsharded" {
  unsharded_by uni_test.go "$(printf 'package thing\n\nimport "testing"\n\nfunc TestÜber(t *testing.T) {}\n')" TestÜber
}

# Review of #316, round 3, finding 1: the declared names come from the files
# go itself builds for the race run (go list -race), so a test in a file
# built only on this platform is declared, and must report its result; a
# TestMain is allowed, since a test it stops is a missing result.
@test "race shards: a package with a TestMain and a GOOS-suffixed test file still shards; go list decides which files count" {
  printf 'package thing\n\nimport (\n\t"os"\n\t"testing"\n)\n\nfunc TestMain(m *testing.M) {\n\tos.Exit(m.Run())\n}\n' > "$WORK/domain/thing/main_test.go"
  printf 'package thing\n\nimport "testing"\n\nfunc TestOnLinux(t *testing.T) {}\n' > "$WORK/domain/thing/x_linux_test.go"
  printf 'package thing\n\nimport "testing"\n\nfunc TestOnWindows(t *testing.T) {}\n' > "$WORK/domain/thing/x_windows_test.go"
  printf '//go:build unix\n\npackage thing\n\nimport "testing"\n\nfunc TestCons(t *testing.T) {}\n' > "$WORK/domain/thing/cons_test.go"
  printf '//go:build ignore\n\npackage thing\n\nimport "testing"\n\nfunc TestIgnored(t *testing.T) {}\n' > "$WORK/domain/thing/ign_test.go"
  SHARD_EVENTS="TestOnLinux TestCons" shard_fixture 12
  record_go_args
  gates . --only race
  [ "$(gs race)" = pass ]
  [[ "$(gd race)" == *"./domain/thing in 3 shards"* ]]
  for w in base head; do
    [ "$(shard_args "$w" -skip | wc -l)" = 1 ]
    # The test files were asked of go, for the race build, in each snapshot.
    awk -F '\t' -v w="$w" '$1 == w && $2 == "list" && $3 == "-race" && /TestGoFiles/ && /XTestGoFiles/ && $NF == "./domain/thing"' "$T/goargs" | grep -q .
  done
  [ "$(passes TestOnLinux)" = 1 ]
  [ "$(passes TestCons)" = 1 ]
  for t in TestOnWindows TestIgnored; do
    ! shard_names head | grep -qx "$t" || false
    ! shard_args head -skip | pat_names | grep -qx "$t" || false
  done
  # A test of a listed file is declared: one its shard never reports fails.
  jq -c 'select(.Test != "TestOnLinux")' "$T/race.json" > "$T/race.new"; mv "$T/race.new" "$T/race.json"
  gates . --only race
  [ "$(gs race)" = fail ]
  [[ "$(gd race)" == *TestOnLinux*"0 result(s)"* ]]
}

@test "race shards: a TestMain that stops the catch-all early (failfast) fails the gate, even when the baseline excuses the failure" {
  shard_fixture 12
  record_go_args
  gates . --only race
  [ "$(gs race)" = pass ]
  # The catch-all's names, in the order the run reports tests.
  shard_args head -skip | pat_names | LC_ALL=C sort > "$T/others"
  declared 12 | LC_ALL=C comm -23 - "$T/others" > "$T/catch.set"
  jq -r 'select(.Action == "pass") | .Test // empty' "$T/race.json" | grep -Fxf "$T/catch.set" > "$T/catch"
  [ "$(wc -l < "$T/catch")" -ge 2 ]
  first="$(head -n 1 "$T/catch")"; later="$(sed -n 2p "$T/catch")"
  # The first catch-all test fails at the base and the head: excused.
  for f in race race-base; do
    jq -c --arg t "$first" 'if .Test == $t and .Action == "pass" then .Action = "fail"
                            elif (.Test // null) == null and .Action == "pass" then .Action = "fail" else . end' "$T/$f.json" > "$T/$f.new"
    mv "$T/$f.new" "$T/$f.json"
  done
  rm -f "$T/trusted/baselines/$BASE.json"
  gates . --only race
  [ "$(gs race)" = pass ]
  # With -failfast the catch-all stops after it: the later tests never report.
  GO_SHARD_FAILFAST=1 gates . --only race
  [ "$(gs race)" = fail ]
  [[ "$(gd race)" == *"$later"*"0 result(s)"* ]]
}

# Review of #316, round 5: a TestMain doc comment is not a second TestMain;
# the package shards, and its declared names stay checked.
@test "race shards: a TestMain with its doc comment still shards, and a failfast stop is still caught" {
  printf 'package thing\n\nimport (\n\t"flag"\n\t"os"\n\t"testing"\n)\n\n// TestMain sets up the test environment.\nfunc TestMain(m *testing.M) {\n\tflag.Set("test.failfast", "true")\n\tos.Exit(m.Run())\n}\n' \
    > "$WORK/domain/thing/main_test.go"
  shard_fixture 12
  record_go_args
  gates . --only race
  [ "$(gs race)" = pass ]
  [[ "$(gd race)" == *"./domain/thing in 3 shards"* ]]
  shard_args head -skip | pat_names | LC_ALL=C sort > "$T/others"
  declared 12 | LC_ALL=C comm -23 - "$T/others" > "$T/catch.set"
  jq -r 'select(.Action == "pass") | .Test // empty' "$T/race.json" | grep -Fxf "$T/catch.set" > "$T/catch"
  [ "$(wc -l < "$T/catch")" -ge 2 ]
  first="$(head -n 1 "$T/catch")"; later="$(sed -n 2p "$T/catch")"
  for f in race race-base; do
    jq -c --arg t "$first" 'if .Test == $t and .Action == "pass" then .Action = "fail"
                            elif (.Test // null) == null and .Action == "pass" then .Action = "fail" else . end' "$T/$f.json" > "$T/$f.new"
    mv "$T/$f.new" "$T/$f.json"
  done
  rm -f "$T/trusted/baselines/$BASE.json"
  gates . --only race
  [ "$(gs race)" = pass ]
  GO_SHARD_FAILFAST=1 gates . --only race
  [ "$(gs race)" = fail ]
  [[ "$(gd race)" == *"$later"*"0 result(s)"* ]]
}

@test "race shards: go list failing for the test files runs the package unsharded" {
  shard_fixture 12
  record_go_args
  GO_LIST_FILES_RC=1 gates . --only race
  [ "$(gs race)" = pass ]
  for w in base head; do [ -z "$(shard_runs "$w")" ]; [ -z "$(shard_args "$w" -skip)" ]; done
}

@test "race shards: go list naming a file not in the tree, or an odd name, runs the package unsharded" {
  shard_fixture 12
  record_go_args
  for l in "many_test.go thing_test.go ghost_test.go" "many_test.go thing_test.go ../x_test.go"; do
    : > "$T/goargs"
    GO_LIST_FILES="$l" gates . --only race
    [ "$(gs race)" = pass ]
    [ -z "$(shard_runs head)" ]
    [ -z "$(shard_args head -skip)" ]
  done
}

# Review of #316, round 4, finding 7: a go list that exits 0 but whose
# answer was cut short must not shrink the declared names.
@test "race shards: a go list answer with no end marker, though it exits 0, runs the package unsharded" {
  shard_fixture 12
  record_go_args
  GO_LIST_NO_END=1 gates . --only race
  [ "$(gs race)" = pass ]
  for w in base head; do [ -z "$(shard_runs "$w")" ]; [ -z "$(shard_args "$w" -skip)" ]; done
}

@test "race shards: a go list answer whose names disagree with its counts, though it exits 0, runs the package unsharded" {
  shard_fixture 12
  record_go_args
  # Two files counted, one delivered (a truncated answer); then one counted, two delivered.
  for c in "2 1" "1 0"; do
    : > "$T/goargs"
    GO_LIST_COUNT="$c" gates . --only race
    [ "$(gs race)" = pass ]
    [ -z "$(shard_runs head)" ]
    [ -z "$(shard_args head -skip)" ]
  done
}

# Review of #316, round 4, finding 1: every func Test/Fuzz anywhere on a
# line, and every TestMain, must be one the scanner accepted.
@test "race shards: a test declared after a comment on its line runs the package unsharded" {
  unsharded_by c_test.go "$(printf 'package thing\n\nimport "testing"\n\n/* regression\n */func TestC(t *testing.T) {\n    t.Fatal("regression")\n}\n')" TestC
}

@test "race shards: a test whose name follows func on the next line runs the package unsharded" {
  unsharded_by d_test.go "$(printf 'package thing\n\nimport "testing"\n\nvar _ = 1 /* x */; func\nTestD(t *testing.T) {}\n')" TestD
}

@test "race shards: a TestMain named anywhere but its one gofmt declaration runs the package unsharded" {
  unsharded_by main_test.go "$(printf 'package thing\n\nimport (\n\t"os"\n\t"testing"\n)\n\nfunc TestMain(m *testing.M) {\n\tos.Exit(m.Run())\n}\n\nvar _ = TestMain\n')"
}

@test "race shards: a TestMain not in gofmt's form runs the package unsharded" {
  unsharded_by main_test.go "$(printf 'package thing\n\nimport (\n\t"os"\n\t"testing"\n)\n\nfunc TestMain(m *testing.M){\n\tos.Exit(m.Run())\n}\n')"
}

@test "race shards: a symlinked test file runs the package unsharded" {
  printf 'package thing\n\nimport "testing"\n\nfunc TestLinked(t *testing.T) {}\n' > "$WORK/domain/thing/real.go.txt"
  ln -s real.go.txt "$WORK/domain/thing/link_test.go"
  unsharded_by keep.txt x TestLinked
}

@test "race shards: a test file go never builds (_ or . first) neither shards nor stops sharding" {
  printf 'package thing\n\nimport "testing"\n\nfunc TestIgn(t *testing.T) {}\n' > "$WORK/domain/thing/_ign_test.go"
  printf 'package thing\n\nimport "testing"\n\nfunc TestDot(t *testing.T) {}\n' > "$WORK/domain/thing/.dot_test.go"
  shard_fixture 12
  record_go_args
  gates . --only race
  [ "$(gs race)" = pass ]
  [ "$(shard_args head -skip | wc -l)" = 1 ]
  for t in TestIgn TestDot; do
    ! shard_names head | grep -qx "$t" || false
    ! shard_args head -skip | pat_names | grep -qx "$t" || false
  done
}

@test "race shards: a test its shard reports twice fails the gate, even when both runs pass" {
  shard_fixture 12
  gates . --only race
  [ "$(gs race)" = pass ]
  GO_SHARD_TWICE_ON=Test05 gates . --only race
  [ "$(gs race)" = fail ]
  [[ "$(gd race)" == *incomplete*Test05* ]]
}

@test "race shards: a shard that crashes fails the gate" {
  shard_fixture 12
  gates . --only race
  [ "$(gs race)" = pass ]
  GO_SHARD_CRASH_ON=Test05 gates . --only race
  [ "$(gs race)" = fail ]
  [[ "$(gd race)" == *"exited 2"* ]]
}

@test "race shards: a shard that times out fails the gate; each shard has the race limit" {
  shard_fixture 12
  gates . --only race
  record_go_args
  ARB_RACE_TEST_TIMEOUT=9m GO_SHARD_TIMEOUT_ON=Test08 gates . --only race
  [ "$(gs race)" = fail ]
  [[ "$(gd race)" == *panicked* ]]
  [ -z "$(go_test_kinds | grep ' race ' | grep -v ' 9m$')" ]
}

@test "race shards: one failing shard fails the package, whichever shard it is; its failure is new" {
  shard_fixture 12
  gates . --only race
  # Test01, Test02 and Test03 fall in three different shards.
  for t in Test01 Test02 Test03; do
    jq -c --arg t "$t" 'if .Test == $t and .Action == "pass" then .Action = "fail" else . end' "$T/race-base.json" > "$T/race.json"
    gates . --only race
    [ "$(gs race)" = fail ]
    [ "$(j ".new_failures | index(\"example.com/m/domain/thing $t\") != null")" = true ]
    [ "$(j '.new_failures | index("example.com/m/domain/thing (package)") != null')" = true ]
  done
}

@test "race shards: a test that fails in one shard and passes in another is a failure" {
  shard_fixture 12
  gates . --only race
  jq -c 'if .Test == "Test02" and .Action == "pass" then .Action = "fail" else . end' "$T/race-base.json" > "$T/race.json"
  GO_SHARD_PASS_OTHERS=1 gates . --only race
  [ "$(gs race)" = fail ]
  [[ "$(gd race)" == *"not its shard"* ]]
}

@test "race shards: TestMain failing in one shard is caught, and its output is in the race log" {
  shard_fixture 12
  gates . --only race
  GO_SHARD_TESTMAIN_FAIL_ON=Test03 gates . --only race
  [ "$(gs race)" = fail ]
  grep -q 'TestMain: setup failed' "$(evidence)/logs/race.json"
}

@test "race shards: the shard logs are merged into the one race log the secrets scan reads" {
  shard_fixture 12
  gates . --only race
  [ "$(gs race)" = pass ]
  [ "$(jq -r 'select(.Action == "pass" and .Test != null) | .Test' "$(evidence)/logs/race.json" | LC_ALL=C sort | tr '\n' ,)" = \
    "$(declared 12 | tr '\n' ,)" ]
  [ "$(ls "$(evidence)/logs" | grep -E '^race.*\.json$' | sort | tr '\n' ,)" = race-base.json,race.json, ]
}

@test "race shards: each shard takes its own semaphore slot, and shards run at once" {
  shard_fixture 12
  ARB_TEST_SEM_LIMIT=3 GO_SHARD_HOOK='sleep 1' gates . --only race
  [ "$(gs race)" = pass ]
  [ -e "$T/sem/slot.2" ]
}

@test "race shards: a package declaring fewer than ARB_RACE_SHARD_MIN_TESTS tests is not sharded" {
  shard_fixture 12
  record_go_args
  ARB_RACE_SHARD_MIN_TESTS=100 gates . --only race
  [ "$(gs race)" = pass ]
  [ -z "$(shard_runs head)" ]
  [ -z "$(shard_args head -skip)" ]
}

@test "race shards: each shard's pattern is its names, anchored whole" {
  shard_fixture 12
  record_go_args
  gates . --only race
  [ "$(gs race)" = pass ]
  [ "$(shard_runs head | grep -cvE '^\^\((Test[0-9A-Za-z]+\|)*Test[0-9A-Za-z]+\)\$$')" = 0 ]
  [ "$(shard_args head -skip | grep -cvE '^\^\((Test[0-9A-Za-z]+\|)*Test[0-9A-Za-z]+\)\$$')" = 0 ]
}

@test "race shards: a shard exiting 1 without a failure fails the gate, even beside a failure the baseline excuses" {
  shard_fixture 12
  jq -c 'if (.Test == "Test07" or .Test == null) and .Action == "pass" then .Action = "fail" else . end' "$T/race-base.json" > "$T/race.new"
  cp "$T/race.new" "$T/race-base.json"; cp "$T/race.new" "$T/race.json"
  gates . --only race
  [ "$(gs race)" = pass ]
  GO_SHARD_RC=1 gates . --only race
  [ "$(gs race)" = fail ]
  [[ "$(gd race)" == *"exited 1 without reporting a failure"* ]]
}

@test "race shards: a shard that cannot get a semaphore slot in time fails the gate" {
  shard_fixture 12
  gates . --only race
  # One slot: one shard holds it for 3s and the others give up after 1s.
  ARB_TEST_SEM_LIMIT=1 ARB_TEST_SEM_TIMEOUT=1 GO_SHARD_HOOK='sleep 3' gates . --only race
  [ "$(gs race)" = fail ]
  [[ "$(gd race)" == *semaphore* ]]
}

# --- Race shards: review of #316

# pass_alone <name>: the first re-run passes <name> alone.
pass_alone() { { ev domain/thing "$1" run; ev domain/thing "$1" pass; ev domain/thing - pass; } > "$T/rerun1.json"; }

@test "race shards: a shard failing outside any test fails the gate, even when another shard's failure is flaky" {
  shard_fixture 12
  gates . --only race
  # Test01 and Test02 fall in different shards.
  jq -c 'if .Test == "Test02" and .Action == "pass" then .Action = "fail" else . end' "$T/race-base.json" > "$T/race.json"
  pass_alone Test02
  GO_SHARD_TEARDOWN_FAIL_ON=Test01 gates . --only race
  [ "$(gs race)" = fail ]
  [[ "$(gd race)" == *"outside any test"* ]]
}

@test "race shards: a panic after a reported failure fails the gate; isolation never clears it" {
  shard_fixture 12
  gates . --only race
  pass_alone Test02
  for rc in 1 2; do
    GO_SHARD_PANIC_ON=Test02 GO_SHARD_PANIC_RC=$rc gates . --only race
    [ "$(gs race)" = fail ]
    [ "$(j '.flaky | length')" = 0 ]
  done
  GO_SHARD_PANIC_ON=Test02 GO_SHARD_PANIC_RC=1 gates . --only race
  [[ "$(gd race)" == *panic* ]]
  # A binary killed by a signal: go test says so and exits 1.
  GO_SHARD_PANIC_ON=Test02 GO_SHARD_PANIC_RC=1 GO_SHARD_PANIC_MSG='signal: killed' gates . --only race
  [ "$(gs race)" = fail ]
  [[ "$(gd race)" == *crashed* ]]
  [ "$(j '.flaky | length')" = 0 ]
}

@test "race shards: a shard exiting with an abnormal status fails the gate even with a reported failure" {
  shard_fixture 12
  gates . --only race
  jq -c 'if .Test == "Test02" and .Action == "pass" then .Action = "fail" else . end' "$T/race-base.json" > "$T/race.json"
  pass_alone Test02
  GO_SHARD_FAIL_RC=2 gates . --only race
  [ "$(gs race)" = fail ]
  [[ "$(gd race)" == *"exited 2"* ]]
}

@test "race shards: a name run twice (internal and external test) with a failure fails the gate, even beside a baseline package failure" {
  shard_fixture 12
  for f in race race-base; do
    jq -c 'if (.Test == "Test05" or .Test == null) and .Action == "pass" then .Action = "fail" else . end' "$T/$f.json" > "$T/$f.new"
    mv "$T/$f.new" "$T/$f.json"
  done
  gates . --only race
  [ "$(gs race)" = pass ]
  GO_SHARD_DUP_ON=Test02 gates . --only race
  [ "$(gs race)" = fail ]
  [[ "$(gd race)" == *"more than once"* ]]
}

@test "race shards: a test reported only by a shard it was not assigned to is incomplete" {
  shard_fixture 12
  gates . --only race
  GO_SHARD_MISROUTE=Test04 gates . --only race
  [ "$(gs race)" = fail ]
  [[ "$(gd race)" == *incomplete*Test04* ]]
}

@test "race shards: the modulus is the configured shard count, so a test moves no other even below it" {
  SHARD_DECL="Test01 Test03" SHARD_EVENTS="Test01 Test03" shard_fixture 0
  export ARB_RACE_SHARD_MIN_TESTS=2 ARB_RACE_SHARDS=5
  record_go_args
  gates . --only race
  [ "$(gs race)" = pass ]
  [ -n "$(shard_args head -skip)" ]
  shard_sets head > "$T/before"
  { ev domain/thing Test02 run; ev domain/thing Test02 pass; cat "$T/race.json"; } > "$T/race.new"
  mv "$T/race.new" "$T/race.json"
  declare_test Test02
  : > "$T/goargs"
  gates . --only race
  [ "$(gs race)" = pass ]
  [ "$(passes Test02)" = 1 ]
  [ "$(shard_sets head | sed 's/Test02 //' | grep -v '^$' | sort)" = "$(grep -v '^$' "$T/before" | sort)" ]
}

@test "race shards: a failing wc never merges two shards into one run" {
  shard_fixture 12
  gates . --only race
  [ "$(gs race)" = pass ]
  stub wc 'exit 1'
  gates . --only race
  if [ "$(gs race)" = pass ]; then
    for t in $(declared 12); do [ "$(passes "$t")" = 1 ]; done
  fi
}

@test "race shards: a shard whose results the evidence reader reports with an error fails the gate" {
  shard_fixture 12
  gates . --only race
  [ "$(gs race)" = pass ]
  # jq reads one shard's log in full, then exits non-zero.
  stub jq 'for a in "$@"; do l="$a"; done
case "$l" in */race.jobs/j2/log) "'"$T"'/bin/jq" "$@"; exit 5 ;; esac
exec "'"$T"'/bin/jq" "$@"'
  gates . --only race
  [ "$(gs race)" = fail ]
  [[ "$(gd race)" == *"cannot read the results"* ]]
}

@test "race shards: a name the partition loses fails the gate (the shards must cover the declared names exactly)" {
  shard_fixture 12
  gates . --only race
  [ "$(gs race)" = pass ]
  # awk's partition step drops Test03 and still exits 0.
  stub awk 'case "$*" in *"\$1 == k"*) "'"$T"'/bin/awk" "$@" | grep -vx Test03; exit 0 ;; esac
exec "'"$T"'/bin/awk" "$@"'
  gates . --only race
  [ "$(gs race)" = fail ]
  [[ "$(gd race)" == *"split the tests"* ]]
}

@test "race shards: ARB_RACE_SHARDS and ARB_RACE_SHARD_MIN_TESTS must be positive integers" {
  touch_go
  ARB_RACE_SHARDS=x gates;             [ "$status" -eq 2 ]
  ARB_RACE_SHARDS=0 gates;             [ "$status" -eq 2 ]
  ARB_RACE_SHARD_MIN_TESTS=0 gates;    [ "$status" -eq 2 ]
  ARB_RACE_SHARD_MIN_TESTS='' gates;   [ "$status" -eq 2 ]
  ARB_RACE_SHARDS=1 gates;             [ "$status" -eq 0 ]
}

@test "race shards: real go test: subtests, Example and Fuzz names each run exactly once" {
  local gobin; gobin="$(PATH="$ORIG_PATH" command -v go || true)"
  [ -n "$gobin" ] && PATH="$ORIG_PATH" command -v gcc >/dev/null || skip "needs go and a C compiler (-race)"
  rm "$T/stubs/go"
  export PATH="$T/stubs:$T/bin:$ORIG_PATH" GOFLAGS=-mod=mod GOPROXY=off GOTOOLCHAIN=local
  { printf 'package thing\n\nimport (\n\t"fmt"\n\t"testing"\n)\n\n'
    for i in $(seq 1 12); do printf 'func Test%s(t *testing.T) { t.Run("sub", func(t *testing.T) {}) }\n' "$i"; done
    printf 'func Test_x(t *testing.T) {}\n'
    printf 'func FuzzF(f *testing.F) { f.Add(1); f.Fuzz(func(t *testing.T, n int) {}) }\n'
    printf 'func Example() {\n\tfmt.Println(1)\n\t// Output: 1\n}\n'
    printf 'func Example_quiet() {\n\tfmt.Println(1)\n}\n'; } > "$WORK/domain/thing/many_test.go"
  printf 'package thing_test\n\nimport "testing"\n\nfunc TestExternal(t *testing.T) {}\n' > "$WORK/domain/thing/ext_test.go"
  change
  set_base
  touch_go
  export ARB_RACE_SHARD_MIN_TESTS=4 ARB_RACE_SHARDS=3
  gates . --only race
  [ "$(gs race)" = pass ]
  [[ "$(gd race)" == *"./domain/thing in 3 shards"* ]]
  L="$(evidence)/logs/race.json"
  # Unanchored, Test1 would also run Test10, Test11 and Test12.
  for t in Test1 Test10 Test11 Test12 Test9 Test_x FuzzF Example TestRoot TestA TestExternal; do
    [ "$(jq -r --arg t "$t" 'select(.Action == "pass" and .Test == $t) | .Test' "$L" | wc -l)" = 1 ]
  done
  [ "$(jq -r 'select(.Action == "pass" and .Test == "Test5/sub") | .Test' "$L" | wc -l)" = 1 ]
}

# --- Fatal evidence: every race run, sharded or not (review of #316, round 2)

# race_fail_base: the race baseline fails TestA and the package (TestRoot passes).
race_fail_base() {
  { ev domain/thing TestA run; ev domain/thing TestA fail; ev domain/thing TestRoot run; ev domain/thing TestRoot pass
    ev domain/thing - fail; } > "$T/race-base.json"
}

@test "race: a panic, fatal error, signal or killed test beside a failure the baseline excuses fails the gate (unsharded)" {
  touch_go
  race_fail_base
  for msg in 'panic: boom' 'fatal error: concurrent map writes' 'signal: killed' '*** Test killed with quit: ran too long (11m0s).'; do
    { ev domain/thing TestA run; out domain/thing TestA "$msg"; ev domain/thing TestA fail
      ev domain/thing TestRoot run; ev domain/thing TestRoot pass; ev domain/thing - fail; } > "$T/race.json"
    gates . --only race
    [ "$(gs race)" = fail ]
    [[ "$(gd race)" == *"panicked or crashed"* ]]
  done
  # The same diagnostic outside any test.
  { ev domain/thing TestA run; ev domain/thing TestA fail; ev domain/thing TestRoot run; ev domain/thing TestRoot pass
    out domain/thing - 'fatal error: all goroutines are asleep - deadlock!'; ev domain/thing - fail; } > "$T/race.json"
  gates . --only race
  [ "$(gs race)" = fail ]
  [[ "$(gd race)" == *"panicked or crashed"* ]]
}

# raw <pkg> <test|-> <text>: one output event of <text> exactly (no newline added).
raw() {
  if [ "$2" = - ]; then jq -nc --arg p "example.com/m/$1" --arg o "$3" '{Action:"output", Package:$p, Output:$o}'
  else jq -nc --arg p "example.com/m/$1" --arg t "$2" --arg o "$3" '{Action:"output", Package:$p, Test:$t, Output:$o}'; fi
}

# Review of #316, round 3, finding 2: go test writes a crash's diagnostic
# without first ending the line the binary left unfinished.
@test "race: a crash diagnostic after unterminated package output, or split across events, fails the gate (unsharded)" {
  touch_go
  race_fail_base
  for msg in 'signal: killed' 'panic: boom' 'fatal error: out of memory' '*** Test killed: ran too long'; do
    # After output with no newline, in one event.
    { ev domain/thing TestA run; ev domain/thing TestA fail; ev domain/thing TestRoot run; ev domain/thing TestRoot pass
      raw domain/thing - "teardown...$msg"$'\n'; ev domain/thing - fail; } > "$T/race.json"
    gates . --only race
    [ "$(gs race)" = fail ]
    [[ "$(gd race)" == *"panicked or crashed"* ]]
    # After output with no newline, in the next event.
    { ev domain/thing TestA run; ev domain/thing TestA fail; ev domain/thing TestRoot run; ev domain/thing TestRoot pass
      raw domain/thing - 'teardown...'; raw domain/thing - "$msg"$'\n'; ev domain/thing - fail; } > "$T/race.json"
    gates . --only race
    [ "$(gs race)" = fail ]
    [[ "$(gd race)" == *"panicked or crashed"* ]]
    # Split across two events, at the start of a line of a test's output.
    { ev domain/thing TestA run; raw domain/thing TestA 'x'$'\n'"${msg:0:4}"; raw domain/thing TestA "${msg:4}"$'\n'
      ev domain/thing TestA fail; ev domain/thing TestRoot run; ev domain/thing TestRoot pass; ev domain/thing - fail; } > "$T/race.json"
    gates . --only race
    [ "$(gs race)" = fail ]
    [[ "$(gd race)" == *"panicked or crashed"* ]]
  done
}

# Review of #316, round 3, finding 3: the merge must see one record for every
# scheduled run, never judge what is left.
@test "race shards: a run whose record collection loses fails the gate, whatever the other runs say" {
  shard_fixture 12
  gates . --only race
  [ "$(gs race)" = pass ]
  # The record step for j1 prints nothing and exits 0.
  stub jq 'case " $* " in *" --arg j j1 "*"--rawfile names"*) exit 0 ;; esac
exec "'"$T"'/bin/jq" "$@"'
  gates . --only race
  [ "$(gs race)" = fail ]
  [[ "$(gd race)" == *"not every go test -race run gave one record"* ]]
  # The record step for j1 labels it j9, a run never scheduled.
  stub jq 'case " $* " in *" --arg j j1 "*"--rawfile names"*)
  for x in "$@"; do shift; [ "$x" != j1 ] || x=j9; set -- "$@" "$x"; done ;; esac
exec "'"$T"'/bin/jq" "$@"'
  gates . --only race
  [ "$(gs race)" = fail ]
  [[ "$(gd race)" == *"not every go test -race run gave one record"* ]]
}

@test "race: a package failing outside any test fails the gate even when the baseline package fails (unsharded)" {
  touch_go
  race_fail_base
  { ev domain/thing TestA run; ev domain/thing TestA pass; ev domain/thing TestRoot run; ev domain/thing TestRoot pass
    ev domain/thing - fail; } > "$T/race.json"
  gates . --only race
  [ "$(gs race)" = fail ]
  [[ "$(gd race)" == *"outside any test"* ]]
}

@test "race: a test run twice, failing then passing, fails the gate beside a baseline package failure (unsharded)" {
  touch_go
  { ev domain/thing TestA run; ev domain/thing TestA pass; ev domain/thing TestB run; ev domain/thing TestB fail
    ev domain/thing TestRoot run; ev domain/thing TestRoot pass; ev domain/thing - fail; } > "$T/race-base.json"
  { ev domain/thing TestA run; ev domain/thing TestA fail; ev domain/thing TestA run; ev domain/thing TestA pass
    ev domain/thing TestB run; ev domain/thing TestB fail
    ev domain/thing TestRoot run; ev domain/thing TestRoot pass; ev domain/thing - fail; } > "$T/race.json"
  gates . --only race
  [ "$(gs race)" = fail ]
  [[ "$(gd race)" == *"more than once"* ]]
}

@test "race: a second run of a test that never finishes fails the gate (unsharded)" {
  touch_go
  { ev domain/thing TestA run; ev domain/thing TestA pass; ev domain/thing TestB run; ev domain/thing TestB fail
    ev domain/thing TestRoot run; ev domain/thing TestRoot pass; ev domain/thing - fail; } > "$T/race-base.json"
  { ev domain/thing TestA run; ev domain/thing TestA pass; ev domain/thing TestB run; ev domain/thing TestB fail
    ev domain/thing TestRoot run; ev domain/thing TestRoot pass; ev domain/thing TestA run; ev domain/thing - fail; } > "$T/race.json"
  gates . --only race
  [ "$(gs race)" = fail ]
  [[ "$(gd race)" == *unfinished*TestA* ]]
}

@test "race: a line of race output that is not a go test event fails the gate (unsharded)" {
  touch_go
  { pass_all; printf '%s\n' '{"Action":"output","Output":"Te'; } > "$T/race.json"
  gates . --only race
  [ "$(gs race)" = fail ]
  [[ "$(gd race)" == *"not a go test event"* ]]
}

@test "race: an unsharded run exiting 2 fails the gate even with a failure the baseline excuses" {
  touch_go
  race_fail_base
  cp "$T/race-base.json" "$T/race.json"
  gates . --only race
  [ "$(gs race)" = pass ]
  GO_TEST_RC=2 gates . --only race
  [ "$(gs race)" = fail ]
  [[ "$(gd race)" == *"exited 2"* ]]
}

@test "race: results that contradict each other fail the gate even when the baseline excuses every failure (unsharded)" {
  touch_go
  race_fail_base
  cp "$T/race-base.json" "$T/race.json"
  gates . --only race
  [ "$(gs race)" = pass ]
  # go test exiting 0 with a reported failure.
  GO_TEST_RC=0 gates . --only race
  [ "$(gs race)" = fail ]
  [[ "$(gd race)" == *"exited 0 but reported a failure"* ]]
  # A package that passed beside a failing test.
  { ev domain/thing TestA run; ev domain/thing TestA fail; ev domain/thing TestRoot run; ev domain/thing TestRoot pass
    ev domain/thing - pass; } > "$T/race.json"
  GO_TEST_RC=1 gates . --only race
  [ "$(gs race)" = fail ]
  [[ "$(gd race)" == *"passed with a failing test"* ]]
  # Two package results.
  { ev domain/thing - pass; cat "$T/race-base.json"; } > "$T/race.json"
  gates . --only race
  [ "$(gs race)" = fail ]
  [[ "$(gd race)" == *"2 package results"* ]]
}

@test "race: a raced package with no result fails the gate, even when other packages report clean results" {
  touch_go
  gates . --only race
  [ "$(gs race)" = pass ]
  { ev adapter/x TestX run; ev adapter/x TestX pass; ev adapter/x - pass; } > "$T/race.json"
  gates . --only race
  [ "$(gs race)" = fail ]
  [[ "$(gd race)" == *"example.com/m/domain/thing: no package result"* ]]
}

@test "race: a go test -race that exits 0 and prints nothing fails the gate" {
  touch_go
  : > "$T/race.json"
  GO_TEST_RC=0 gates . --only race
  [ "$(gs race)" = fail ]
  [[ "$(gd race)" == *"no go test results"* ]]
}

@test "race: a re-run that passes its test, then panics, earns no flaky credit" {
  touch_go
  head_fail "$T/race.json"
  { ev domain/thing TestA run; ev domain/thing TestA pass; out domain/thing - 'panic: in teardown'; ev domain/thing - pass; } > "$T/rerun1.json"
  gates . --only race
  [ "$(gs race)" = fail ]
  [ "$(nflaky)" = 0 ]
}

# load_rerun_evidence: rerun_evidence and the definitions it shares, from gates.sh.
load_rerun_evidence() {
  local g="$BATS_TEST_DIRNAME/../../scripts/arb/lib/gates.sh"
  eval "$(sed -n "/^EV_JQ='/,/^'\$/p" "$g")"
  eval "$(sed -n '/^rerun_evidence() {/,/^}/p' "$g")"
}

@test "rerun_evidence: a re-run with fatal evidence earns nothing, whatever its test did" {
  load_rerun_evidence
  P=example.com/m/domain/thing
  # The review's case: the test passes, then the teardown panics and the run dies.
  { ev domain/thing TestRoot run; ev domain/thing TestRoot pass; out domain/thing - 'panic: teardown'; ev domain/thing - fail; } > "$T/r1"
  [ "$(rerun_evidence "$T/r1" "$P" TestRoot 137)" = null ]
  [ "$(rerun_evidence "$T/r1" "$P" TestRoot 1)" = null ]
  # A package failure no test explains, with no diagnostic.
  { ev domain/thing TestRoot run; ev domain/thing TestRoot pass; ev domain/thing - fail; } > "$T/r2"
  [ "$(rerun_evidence "$T/r2" "$P" TestRoot 1)" = null ]
  # A diagnostic attached to the test, in a run that otherwise passed.
  { ev domain/thing TestRoot run; out domain/thing TestRoot '*** Test killed with quit: ran too long (11m0s).'
    ev domain/thing TestRoot pass; ev domain/thing - pass; } > "$T/r3"
  [ "$(rerun_evidence "$T/r3" "$P" TestRoot 0)" = null ]
  # A clean pass still counts.
  { ev domain/thing TestRoot run; ev domain/thing TestRoot pass; ev domain/thing - pass; } > "$T/r4"
  [ "$(rerun_evidence "$T/r4" "$P" TestRoot 0 | jq -r .root)" = pass ]
}

# --- Fail closed on unreadable counts (review of #316, round 2)

@test "go-tests: a jq that fails checking for missing packages fails the gate, never passes it" {
  touch_go
  stub jq 'case "$*" in *"packages[.]"*) exit 5 ;; esac
exec "'"$T"'/bin/jq" "$@"'
  gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
}

@test "race and go-tests: a jq that cannot count the new failures fails the gate, never passes it" {
  touch_go
  head_fail "$T/race.json"
  head_fail "$T/head.json"
  stub jq 'case "$1 $2" in "length "*/race.new|"length "*/new.json) exit 5 ;; esac
exec "'"$T"'/bin/jq" "$@"'
  gates . --only race
  [ "$(gs race)" = fail ]
  gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
}

@test "race: a gate whose packages the race baseline covers never waits for the base's recording lock" {
  touch_go
  gates . --only race
  [ "$(gs race)" = pass ]
  flock "$T/trusted/baselines/$BASE.json.record.lock" sleep 20 3>&- >/dev/null 2>&1 &
  local holder=$!
  sleep 0.5
  local t0; t0="$(date +%s)"
  gates . --only race
  kill "$holder" 2>/dev/null || true
  [ "$(gs race)" = pass ]
  [ $(( $(date +%s) - t0 )) -le 10 ]
}

@test "record-baseline: two recorders of one base record it once; the second refuses after waiting" {
  record_go_args
  export GO_BASE_HOOK='sleep 2'
  for r in run-0001 run-0002; do
    snap | jq -c --arg r "$r" '.init.run_id = $r' > "$T/in.$r"
    { rc=0; sh "$LIB/gates.sh" --init-key init --record-baseline < "$T/in.$r" > "$T/out.$r" 2> "$T/err.$r" 3>&- || rc=$?
      echo "$rc" > "$T/rc.$r"; } &
  done
  wait
  [ "$(cat "$T/rc.run-0001" "$T/rc.run-0002" | sort | tr '\n' ,)" = "0,3," ]
  [ "$(go_test_kinds | grep -c '^base plain suite')" = 1 ]
}

@test "signals: a gate waiting for the base's recording lock stops at once when signalled" {
  touch_go
  mkdir -p "$T/trusted/baselines"
  flock "$T/trusted/baselines/$BASE.json.record.lock" sleep 30 3>&- >/dev/null 2>&1 &
  local holder=$!
  sleep 0.5
  snap > "$T/input"
  sh "$LIB/gates.sh" --init-key init --only race < "$T/input" > "$T/out" 2> "$T/err" 3>&- &
  local pid=$!
  sleep 2
  local t0; t0="$(date +%s)"
  kill -TERM "$pid"
  local rc=0
  wait "$pid" || rc=$?
  kill "$holder" 2>/dev/null || true
  [ "$rc" -eq 1 ]
  [ $(( $(date +%s) - t0 )) -le 3 ]
}

@test "baseline: two gates on one base record each baseline once; the second waits, then reads it" {
  touch_go
  record_go_args
  # Each run at the base takes 2s, so the two gates overlap.
  export GO_RACE_BASE_HOOK='sleep 2' GO_BASE_HOOK='sleep 2'
  for r in run-0001 run-0002; do
    snap | jq -c --arg r "$r" '.init.run_id = $r' > "$T/in.$r"
    sh "$LIB/gates.sh" --init-key init --only race < "$T/in.$r" > "$T/out.$r" 2> "$T/err.$r" 3>&- &
  done
  wait
  for r in run-0001 run-0002; do [ "$(jq -r '.gates.race.status' "$T/out.$r")" = pass ]; done
  [ "$(go_test_kinds | grep -c '^base race suite')" = 1 ]
  [ "$(go_test_kinds | grep -c '^base plain suite')" = 1 ]
  [ "$(jq -r '.race.covered | join(",")' "$T/trusted/baselines/$BASE.json")" = ./domain/thing ]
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

@test "signals: a gate signalled during a check stops there, cleanly, with no verdict" {
  touch_go
  snap > "$T/input"
  mkdir -p "$T/tmpd"
  # The build check waits for a release file (bounded), so the signal lands mid-check.
  TMPDIR="$T/tmpd" GO_BUILD_HOOK=': > "'"$T"'/started"; n=0; until [ -e "'"$T"'/release" ] || [ "$n" -ge 300 ]; do n=$((n + 1)); /bin/sleep 0.1; done' \
    sh "$LIB/gates.sh" --init-key init --slice-key slice --shared-gate "$SHARED" \
    < "$T/input" > "$T/out" 2> "$T/err" 3>&- &
  local pid=$! n=0
  until [ -e "$T/started" ] || [ "$n" -ge 300 ]; do n=$((n + 1)); /bin/sleep 0.1; done
  if [ ! -e "$T/started" ]; then : > "$T/release"; kill "$pid" 2>/dev/null; wait "$pid" || true; false; fi
  : > "$T/stub.log"
  kill -TERM "$pid"
  : > "$T/release"
  local rc=0
  wait "$pid" || rc=$?
  [ "$rc" -eq 1 ]
  [ ! -s "$T/out" ]
  [ ! -e "$(evidence)/summary.json" ]
  run grep -q '^go test' "$T/stub.log"
  [ "$status" -eq 1 ]
  # It exits at the signal; it does not run on into its removed working files.
  [ ! -s "$T/err" ]
  # Its working directory is gone.
  [ -z "$(ls -A "$T/tmpd")" ]
}

@test "signals: a gate signalled with TERM or INT removes the gate container it is running" {
  touch_go
  stub docker 'case "$1" in
  run) for a in "$@"; do printf "%s\n" "$a"; done > "'"$T"'/argv"
       c=""; x=""; for a in "$@"; do [ "$x" != 1 ] || c="$a"; x=""; [ "$a" != --cidfile ] || x=1; done
       printf "c0ffee%s" "$$" > "$c"
       n=0; while [ ! -e "'"$T"'/killed" ] && [ "$n" -lt 100 ]; do sleep 0.1; n=$((n + 1)); done; exit 137 ;;
  rm) for a in "$@"; do id="$a"; done; printf "%s" "$id" > "'"$T"'/killed"; exit 0 ;;
esac'
  export ARB_GATE_RUNNER="$LIB/gate-container.sh" ARB_GATE_IMAGE=arb-gate:test
  snap > "$T/input"
  for sig in TERM INT; do
    rm -f "$T/argv" "$T/killed" "$T/out"; : > "$T/stub.log"
    # A background job starts with INT ignored; perl restores it, as a server would have it.
    perl -e '$SIG{INT} = "DEFAULT"; exec @ARGV' sh "$LIB/gates.sh" --init-key init --slice-key slice --shared-gate "$SHARED" \
      < "$T/input" > "$T/out" 2> "$T/err" 3>&- &
    local pid=$! n=0
    until [ -e "$T/argv" ] || [ "$n" -ge 100 ]; do n=$((n + 1)); sleep 0.1; done
    [ -e "$T/argv" ]
    kill -"$sig" "$pid"
    local rc=0
    wait "$pid" || rc=$?
    [ "$rc" -eq 1 ]
    n=0; until [ -e "$T/killed" ] || [ "$n" -ge 100 ]; do n=$((n + 1)); sleep 0.1; done
    id="$(cat "$T/killed")"
    [[ "$id" == c0ffee* ]]
    [ "$(calls docker | grep -E '^(kill|rm)')" = "rm -f $id" ]
    [ ! -s "$T/out" ]
  done
}

@test "a gate that runs gate containers first runs the reaper, and goes on whatever it finds" {
  touch_go
  stub docker 'case "$1" in
  ps) printf "dead1\n" ;;
  inspect) printf "2147483647 1 %s\n" "$(readlink /proc/self/ns/pid)" ;;
  rm) exit 1 ;;
  *) exit 125 ;;
esac'
  export ARB_GATE_RUNNER="$LIB/gate-container.sh" ARB_GATE_IMAGE=arb-gate:test
  gates . --only sqlc
  [ "$status" -eq 0 ]
  [ "$(calls docker | head -n 1 | cut -d' ' -f1)" = ps ]
  [ "$(calls docker | grep -c '^rm -f dead1$')" = 1 ]
}

@test "signals: a gate signalled while race shards run removes every shard's container" {
  shard_fixture 12
  gates . --only race
  [ "$(gs race)" = pass ]
  # docker runs the command after the image in its -w directory, except a
  # shard (a -run or -skip on a ./dir, not an import path), which logs its container id
  # (the one it wrote to its --cidfile) to $T/shard.<id> and waits (at most
  # 10s) for a removal (rm -f) of that id.
  stub docker 'case "$1" in
  run) shift; n="c0ffee$$"; w=""
       while [ $# -gt 0 ] && [ "$1" != arb-gate:test ]; do
         case "$1" in --cidfile) printf "%s" "$n" > "$2"; shift ;; -w) w="$2"; shift ;; esac; shift
       done
       shift
       case " $* " in *" example.com/"*) ;; *" -run "*|*" -skip "*)
         : > "'"$T"'/shard.$n"; k=0
         while [ ! -e "'"$T"'/killed.$n" ] && [ "$k" -lt 100 ]; do sleep 0.1; k=$((k + 1)); done; exit 137 ;; esac
       cd "$w" && exec "$@" ;;
  rm) for a in "$@"; do id="$a"; done; : > "'"$T"'/killed.$id"; exit 0 ;;
esac'
  export ARB_GATE_RUNNER="$LIB/gate-container.sh" ARB_GATE_IMAGE=arb-gate:test
  snap > "$T/input"
  sh "$LIB/gates.sh" --init-key init --slice-key slice --shared-gate "$SHARED" --only race < "$T/input" > "$T/out" 2> "$T/err" 3>&- &
  local pid=$! n=0
  until [ "$(ls "$T" | grep -c '^shard\.')" -ge 3 ] || [ "$n" -ge 100 ]; do n=$((n + 1)); sleep 0.1; done
  [ "$(ls "$T" | grep -c '^shard\.')" -eq 3 ]
  kill -TERM "$pid"
  local rc=0
  wait "$pid" || rc=$?
  [ "$rc" -eq 1 ]
  for f in "$T"/shard.*; do
    id="${f##*/shard.}"
    n=0; until [ -e "$T/killed.$id" ] || [ "$n" -ge 100 ]; do n=$((n + 1)); sleep 0.1; done
    grep -qx "docker rm -f $id" "$T/stub.log"
  done
}

@test "signals: a race shard still waiting for a semaphore slot never starts once the gate is signalled" {
  shard_fixture 12
  gates . --only race
  stub docker 'case "$1" in
  run) shift; n="c0ffee$$"; w=""
       while [ $# -gt 0 ] && [ "$1" != arb-gate:test ]; do
         case "$1" in --cidfile) printf "%s" "$n" > "$2"; shift ;; -w) w="$2"; shift ;; esac; shift
       done
       shift
       case " $* " in *" example.com/"*) ;; *" -run "*|*" -skip "*)
         : > "'"$T"'/shard.$n"; k=0
         while [ ! -e "'"$T"'/killed.$n" ] && [ "$k" -lt 100 ]; do sleep 0.1; k=$((k + 1)); done; exit 137 ;; esac
       cd "$w" && exec "$@" ;;
  rm) for a in "$@"; do id="$a"; done; : > "'"$T"'/killed.$id"; exit 0 ;;
esac'
  export ARB_GATE_RUNNER="$LIB/gate-container.sh" ARB_GATE_IMAGE=arb-gate:test ARB_TEST_SEM_LIMIT=1
  snap > "$T/input"
  # The gate leads its own process group, so whatever it leaves behind shows.
  "$(PATH=/usr/bin:/bin command -v setsid)" sh -c 'echo $$ > "$1/pg"; exec sh "$2/gates.sh" --init-key init --slice-key slice --shared-gate "$3" --only race' \
    _ "$T" "$LIB" "$SHARED" < "$T/input" > "$T/out" 2> "$T/err" 3>&- &
  local pid=$! n=0
  until [ "$(ls "$T" | grep -c '^shard\.')" -ge 1 ] || [ "$n" -ge 100 ]; do n=$((n + 1)); sleep 0.1; done
  [ "$(ls "$T" | grep -c '^shard\.')" -eq 1 ]
  kill -TERM "$pid"
  wait "$pid" || true
  # The slot is free now: a shard run left waiting for it would start.
  sleep 2
  [ "$(ls "$T" | grep -c '^shard\.')" -eq 1 ]
  # Nothing of the gate is left waiting for a slot.
  [ -z "$(ps -eo pgid=,args= | awk -v g="$(cat "$T/pg")" '$1 == g')" ]
}

@test "signals: a gate signalled during the scripts gate stops at once" {
  printf '#!/bin/sh\necho changed\n' > "$WORK/samples/s/x.sh"
  printf '@test "t" { true; }\n' > "$WORK/samples/s/a_test.bats"
  change
  stub shellcheck 'echo $$ > "'"$T"'/started"; n=0; while [ ! -e "'"$T"'/release" ] && [ "$n" -lt 300 ]; do n=$((n + 1)); /bin/sleep 0.1; done'
  snap > "$T/input"
  sh "$LIB/gates.sh" --init-key init --slice-key slice --shared-gate "$SHARED" --only scripts < "$T/input" > "$T/out" 2> "$T/err" 3>&- &
  local pid=$! n=0
  until [ -e "$T/started" ] || [ "$n" -ge 100 ]; do n=$((n + 1)); sleep 0.1; done
  [ -e "$T/started" ]
  local t0; t0="$(date +%s)"
  kill -TERM "$pid"
  local rc=0
  wait "$pid" || rc=$?
  # The check itself was stopped, not left to run on.
  local alive=0
  sleep 0.5
  ! kill -0 "$(cat "$T/started")" 2>/dev/null || alive=1
  : > "$T/release"
  [ "$alive" -eq 0 ]
  [ "$rc" -eq 1 ]
  [ $(( $(date +%s) - t0 )) -le 5 ]
  [ ! -s "$T/out" ]
}

# --- --repeat (decision 0066) ---------------------------------------------

# repeat_setup: HEAD at the base (a Go module, example.com/m, from mkrepo)
# and a test_defect record for domain/thing:TestRoot.
repeat_setup() {
  REC='. + {test_defect: true, test_file: "domain/thing/thing_test.go"}'
  export ARB_TEST_SEM_LIMIT=2
}
# root_run <n> <pass|fail|skip|pkgfail|dead>: the n-th re-run's events.
root_run() {
  case "$2" in
    pass|fail|skip) { ev domain/thing TestRoot run; ev domain/thing TestRoot "$2"
                      ev domain/thing - "$([ "$2" = fail ] && echo fail || echo pass)"; } > "$T/rerun$1.json" ;;
    pkgfail) { ev domain/thing TestRoot run; ev domain/thing TestRoot pass; ev domain/thing - fail; } > "$T/rerun$1.json" ;;
    dead) ev domain/thing TestRoot run > "$T/rerun$1.json" ;;
  esac
}
all_runs() { local i; for i in $(seq 1 20); do root_run "$i" "$1"; done; }
repeat() { run_lib gates.sh "$(snap | jq -c "${1:-.}")" --init-key init --slice-key slice --repeat; }
REPEAT_JSON() { printf '%s/trusted/evidence/run-0001/%s/repeat.json' "$T" "$(git -C "$WORK" rev-parse HEAD)"; }

@test "rerun_evidence reports the root's own result" {
  root_run 1 skip; root_run 2 fail
  load_rerun_evidence
  [ "$(rerun_evidence "$T/rerun1.json" example.com/m/domain/thing TestRoot 0 | jq -r .root)" = skip ]
  [ "$(rerun_evidence "$T/rerun2.json" example.com/m/domain/thing TestRoot 1 | jq -r .root)" = fail ]
}

@test "repeat proves a race-only test defect at base and head" {
  local gate_in psha base_rec head_rec red_out head ph i
  export ARB_TEST_SEM_LIMIT=2 ARB_GO_TEST_TIMEOUT=11m ARB_RACE_TEST_TIMEOUT=7m
  cp "$WORK/domain/thing/thing_test.go" "$T/base_test.go"
  printf '%s\n' '---' 'slice: defect' 'root_test: domain/thing:TestRoot' 'entry_point: A' \
    'scope_paths: [domain/thing/]' 'test_defect: true' 'race: true' '---' '' '## Task 1: fix the test' \
    '- [ ] fix domain/thing:TestRoot' > "$T/plan.md"
  gate_in="$(jq -nc --arg w "$WORK" --arg ws "$WS" --arg b "$BASE" --arg u "file://$T/origin.git" --arg p "$T/plan.md" \
    '{plan_file:$p, init: {work_dir:$w, workspace:$ws, base_sha:$b, target:"main", branch:"arb/x", run_id:"run-0001", repo_url:$u}}')"
  run_lib slice-check.sh "$gate_in" --init-key init
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = pass ]
  psha="$(j .plan_sha256)"
  gate_in="$(printf '%s' "$gate_in" | jq -c --arg p "$psha" 'del(.plan_file) | . + {race: false, slice: {plan_sha256: $p, race: false}}')"
  # A root that fails only under -race, and only with the base's test file.
  stub go '
( printf go; for a in "$@"; do printf "\t%s" "$a"; done; echo ) >> "'"$T"'/goargs"
r=pass rc=0
case " $* " in *" -race "*) if cmp -s domain/thing/thing_test.go "'"$T"'/base_test.go"; then r=fail rc=1; fi ;; esac
for a in run "$r"; do printf "{\"Action\":\"%s\",\"Package\":\"example.com/m/domain/thing\",\"Test\":\"TestRoot\"}\n" "$a"; done
printf "{\"Action\":\"%s\",\"Package\":\"example.com/m/domain/thing\"}\n" "$r"
exit "$rc"'
  for i in $(seq 1 20); do
    printf 'go\ttest\t-json\t-timeout\t7m\t-race\t-count=1\t-run\t^(TestRoot)$\texample.com/m/domain/thing\n'
  done > "$T/goargs.want"

  run --separate-stderr sh "$BATS_TEST_DIRNAME/../../scripts/arb/lib/gates.sh" --init-key init --slice-key slice --repeat <<< "$gate_in"
  [ "$status" -eq 0 ]
  cmp "$T/goargs.want" "$T/goargs"
  base_rec="$T/trusted/evidence/run-0001/$BASE/repeat.json"
  [ "$output" = "$(cat "$base_rec")" ]
  jq -e --arg b "$BASE" --arg p "$psha" '.race == true and .head_sha == $b and .base_sha == $b and .plan_sha256 == $p
    and .count == 20 and .complete == 20 and .failed == 20 and .passed == 0' "$base_rec"
  run_lib repro-check.sh "$gate_in" --init-key init --slice-key slice red
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = red ]
  red_out="$output"

  printf '// fixed\n' >> "$WORK/domain/thing/thing_test.go"
  change fix
  head="$(head_sha)"
  rm "$T/goargs"
  run --separate-stderr sh "$BATS_TEST_DIRNAME/../../scripts/arb/lib/gates.sh" --init-key init --slice-key slice --repeat <<< "$gate_in"
  [ "$status" -eq 0 ]
  cmp "$T/goargs.want" "$T/goargs"
  head_rec="$T/trusted/evidence/run-0001/$head/repeat.json"
  [ "$output" = "$(cat "$head_rec")" ]
  jq -e --arg h "$head" --arg b "$BASE" --arg p "$psha" '.race == true and .head_sha == $h and .base_sha == $b and .plan_sha256 == $p
    and .count == 20 and .complete == 20 and .passed == 20 and .failed == 0' "$head_rec"
  run_lib repro-check.sh "$(printf '%s' "$gate_in" | jq -c --argjson r "$red_out" '.repro = $r')" \
    --init-key init --slice-key slice --red-key repro kept
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = kept ]
}

@test "repeat uses only the approved race field" {
  local mode other front sel head ph wait_s want i flag limit
  repeat_setup; all_runs pass; record_go_args
  export ARB_GO_TEST_TIMEOUT=11m ARB_RACE_TEST_TIMEOUT=7m
  for mode in false absent true; do
    other=true flag="" limit=11m sel='.race = false'
    [ "$mode" != absent ] || sel='del(.race)'
    if [ "$mode" = true ]; then other=false flag=$'\t-race' limit=7m sel='.race = true'; fi
    REC=". + {test_defect: true, test_file: \"domain/thing/thing_test.go\"} | $sel"
    front="$(printf '%s\n' '---' 'slice: defect' 'test_defect: true' "race: $other" '---')"
    printf '%s\n' "$front" > "$T/plan.md"
    mkdir -p "$WORK/docs"
    printf '%s\nmode %s\n' "$front" "$mode" > "$WORK/docs/plan.md"
    change "plan $mode"
    head="$(head_sha)"
    rm -f "$T/goargs" "$T/rerun.n"
    printf '%s' "$(snap | jq -c ". + {race: $other} | .slice.race = $other")" |
      sh "$LIB/gates.sh" --init-key init --slice-key slice --repeat > "$T/stdout"
    for i in $(seq 1 20); do
      printf 'head\ttest\t-json\t-timeout\t%s%s\t-count=1\t-run\t^(TestRoot)$\texample.com/m/domain/thing\n' "$limit" "$flag"
    done > "$T/goargs.want"
    cmp "$T/goargs.want" "$T/goargs"
    cmp "$T/stdout" "$(REPEAT_JSON)"
    if [ "$mode" = true ]; then
      jq -e '.race == true and .passed == 20' "$T/stdout"
    else
      ph="$(sha256_of "$T/plan.md")"
      wait_s="$(jq .semaphore_wait_seconds "$T/stdout")"
      want="$(printf '%s\n' '{' "  \"head_sha\": \"$head\"," "  \"base_sha\": \"$BASE\"," '  "run_id": "run-0001",' \
        '  "runner": "host",' "  \"plan_sha256\": \"$ph\"," '  "root": {' '    "dir": "domain/thing",' \
        '    "name": "TestRoot"' '  },' '  "count": 20,' '  "complete": 20,' '  "passed": 20,' '  "failed": 0,' \
        '  "incomplete": 0,' "  \"semaphore_wait_seconds\": $wait_s" '}')"
      printf '%s\n' "$want" | cmp - "$T/stdout"
    fi
  done
}

@test "repeat: a record race value other than JSON true stays without -race" {
  local v
  repeat_setup; all_runs pass; record_go_args
  export ARB_GO_TEST_TIMEOUT=11m ARB_RACE_TEST_TIMEOUT=7m
  for v in '"true"' '"-race"' 1 null '[true]' '{}'; do
    REC=". + {test_defect: true, test_file: \"domain/thing/thing_test.go\", race: $v}"
    rm -f "$T/goargs" "$T/rerun.n"
    repeat
    [ "$status" -eq 0 ]
    [ "$(j 'has("race")')" = false ]
    [ "$(j .passed)" = 20 ]
    [ "$(grep -c $'\t-timeout\t11m\t-count=1\t' "$T/goargs")" = 20 ]
    [ "$(grep -c -e -race "$T/goargs" || true)" = 0 ]
  done
}

@test "repeat: a race run that cannot build proves nothing" {
  repeat_setup
  REC="$REC"' | .race = true'
  # What go prints when -race cannot be built: no test events at all.
  stub go 'echo "go: -race requires cgo; enable cgo by setting CGO_ENABLED=1" >&2; exit 2'
  repeat
  [ "$status" -eq 0 ]
  [ "$(j .race)" = true ]
  [ "$(j .failed)" = 0 ]
  [ "$(j .complete)" = 0 ]
  [ "$(j .incomplete)" = 20 ]
  run_lib repro-check.sh "$(snap)" --init-key init --slice-key slice red
  [ "$status" -eq 3 ]
  [[ "$stderr" == *"insufficient evidence"* ]]
}

@test "repeat: the race limit defaults to 120m and a bad one stops before any run" {
  repeat_setup; all_runs pass; record_go_args
  REC="$REC"' | .race = true'
  unset ARB_RACE_TEST_TIMEOUT
  export ARB_GO_TEST_TIMEOUT=11m
  repeat
  [ "$status" -eq 0 ]
  [ "$(grep -c $'\t-timeout\t120m\t-race\t' "$T/goargs")" = 20 ]
  rm "$T/goargs" "$(REPEAT_JSON)"
  export ARB_RACE_TEST_TIMEOUT=soon
  repeat
  [ "$status" -eq 2 ]
  [ -z "$output" ]
  [ ! -e "$T/goargs" ]
  [ ! -e "$(REPEAT_JSON)" ]
}

@test "repeat: a set but empty race limit is refused and a zero limit reaches every run" {
  repeat_setup; all_runs pass; record_go_args
  REC="$REC"' | .race = true'
  unset ARB_GO_TEST_TIMEOUT ARB_RACE_TEST_TIMEOUT
  export ARB_RACE_TEST_TIMEOUT=
  repeat
  [ "$status" -eq 2 ]
  [ -z "$output" ]
  [[ "$stderr" == *'ARB_RACE_TEST_TIMEOUT is not a Go duration:'* ]]
  [ ! -e "$T/goargs" ]
  [ ! -e "$(REPEAT_JSON)" ]
  export ARB_GO_TEST_TIMEOUT=11m
  export ARB_RACE_TEST_TIMEOUT=0
  repeat
  [ "$status" -eq 0 ]
  [ "$(grep -c $'\t-timeout\t0\t-race\t' "$T/goargs")" = 20 ]
  [ "$(grep -c $'\t-timeout\t11m\t' "$T/goargs" || true)" = 0 ]
}

@test "repeat: counts explicit root passes and failures" {
  repeat_setup; all_runs pass; root_run 3 fail; root_run 7 fail
  repeat
  [ "$status" -eq 0 ]
  [ "$(j '[.count, .complete, .passed, .failed, .incomplete] | map(tostring) | join(" ")')" = "20 20 18 2 0" ]
  [ "$(j '.root.dir + ":" + .root.name')" = domain/thing:TestRoot ]
  [ "$(j .head_sha)" = "$BASE" ] && [ "$(j .base_sha)" = "$BASE" ] && [ "$(j .run_id)" = run-0001 ] && [ "$(j .runner)" = host ]
  [ "$(j .plan_sha256 | wc -c)" -eq 65 ]
  [ "$(jq -c . "$(REPEAT_JSON)")" = "$(printf '%s' "$output" | jq -c .)" ]
}

@test "repeat: a skipped root, a package-only failure or a dead run is incomplete" {
  repeat_setup; all_runs pass; root_run 2 skip; root_run 5 pkgfail; root_run 9 dead
  repeat
  [ "$status" -eq 0 ]
  [ "$(j '[.complete, .passed, .failed, .incomplete] | map(tostring) | join(" ")')" = "17 17 0 3" ]
}

@test "repeat: each run gets a fresh snapshot" {
  repeat_setup; all_runs pass
  GO_DIRTY=1 repeat
  [ "$status" -eq 0 ]
  [ ! -e "$T/dirty.log" ]
}

@test "repeat: keeps the check-mode evidence" {
  repeat_setup; all_runs pass
  gates
  ev_dir="$T/trusted/evidence/run-0001/$BASE"
  [ -f "$ev_dir/summary.json" ]
  before="$(cat "$ev_dir/summary.json" "$ev_dir/tamper/findings.json")"
  rm -f "$T/rerun.n"
  repeat
  [ "$status" -eq 0 ]
  [ "$(cat "$ev_dir/summary.json" "$ev_dir/tamper/findings.json")" = "$before" ]
}

@test "repeat: refuses without a test_defect plan" {
  repeat_setup; all_runs pass; REC=''
  repeat
  [ "$status" -eq 3 ]
  [ ! -e "$(REPEAT_JSON)" ]
}

@test "repeat: refuses without a semaphore limit from the environment" {
  repeat_setup; all_runs pass; unset ARB_TEST_SEM_LIMIT
  repeat '. + {test_sem_limit: 2}'
  [ "$status" -eq 3 ]
  [ ! -e "$(REPEAT_JSON)" ]
}

@test "repeat: semaphore unavailable leaves runs incomplete" {
  repeat_setup; all_runs pass
  export ARB_TEST_SEM_LIMIT=1 ARB_TEST_SEM_TIMEOUT=1
  mkdir -p "$T/sem"; exec 8>>"$T/sem/slot.1"; flock -n 8
  repeat
  exec 8>&-
  [ "$status" -eq 0 ]
  [ "$(j .incomplete)" = 20 ]
}

@test "repeat: a semaphore limit that is not a plain positive number refuses" {
  repeat_setup; all_runs pass
  for v in 00 007 99999999999999999999 -1 x ""; do
    export ARB_TEST_SEM_LIMIT="$v"
    repeat
    [ "$status" -eq 3 ]
    [ ! -e "$(REPEAT_JSON)" ]
  done
}

@test "repeat: keeps no run logs in the evidence" {
  repeat_setup; all_runs pass
  repeat
  [ "$status" -eq 0 ]
  [ ! -e "$T/trusted/evidence/run-0001/$BASE/logs/repeat" ]
}

# --- --repeat for a bats root (decision 0203) -----------------------------

# The root title holds regex characters; R_FILTER is its escaped, anchored
# filter, and R_LONGER is a second title that extends it.
R_TITLE='keeps (a.b) [x]? done'
R_FILTER='^keeps \(a\.b\) \[x\]\? done$'
R_LONGER='keeps (a.b) [x]? done twice'

# bats_repeat_setup: a suite at the base, a bats test_defect record for
# $R_TITLE, and a bats stub printing $T/tap<n> and exiting $T/rc<n> on its
# n-th call (argv in $T/argv<n>, the suite it saw in $T/suite<n>).
bats_repeat_setup() {
  mkdir -p "$WORK/tests/arb"
  printf '@test "%s" {\n  true\n}\n@test "%s" {\n  true\n}\n' "$R_TITLE" "$R_LONGER" > "$WORK/tests/arb/r.bats"
  change suite
  set_base
  ROOTS="$(jq -nc --arg n "$R_TITLE" '[{dir: "tests/arb/r.bats", name: $n, kind: "bats"}]')"
  REC='. + {test_defect: true, test_file: "tests/arb/r.bats", race: false}'
  export ARB_TEST_SEM_LIMIT=2
  stub bats 'n=$(( $(cat "'"$T"'/bats.n" 2>/dev/null || echo 0) + 1 )); echo "$n" > "'"$T"'/bats.n"
printf "%s\n" "$@" > "'"$T"'/argv$n"
cp tests/arb/r.bats "'"$T"'/suite$n"
[ ! -e .dirty ] || echo dirty >> "'"$T"'/dirty.log"; : > .dirty
cat "'"$T"'/tap$n"; exit "$(cat "'"$T"'/rc$n")"'
}
# tap <n> <rc> [line...]: the n-th bats run's output and exit status.
tap() {
  local n="$1"
  echo "$2" > "$T/rc$n"; shift 2
  if [ $# -gt 0 ]; then printf '%s\n' "$@" > "$T/tap$n"; else : > "$T/tap$n"; fi
}
tap_pass() { tap "$1" 0 1..1 "ok 1 $R_TITLE"; }
tap_fail() {
  tap "$1" 1 1..1 "not ok 1 $R_TITLE" '# (in test file tests/arb/r.bats, line 2)' "#   \`false' failed" '# ok 1 printed by the test' '#'
}
all_taps() { local i; for i in $(seq 1 20); do tap_pass "$i"; done; }
counts() { j '[.count, .complete, .passed, .failed, .incomplete] | map(tostring) | join(" ")'; }

@test "bats repeat runs one selected test" {
  local i ev_dir before keys ph
  bats_repeat_setup; all_taps; tap_fail 3; tap_fail 7
  # A custom runner, to see that every run goes through it.
  printf '%s\n' 'printf "%s|" "$@" >> "'"$T"'/runner.log"; echo >> "'"$T"'/runner.log"' 'cd "$2" || exit 126' 'shift 2' 'exec "$@"' > "$T/runner.sh"
  export ARB_GATE_RUNNER="$T/runner.sh"
  ev_dir="$T/trusted/evidence/run-0001/$BASE"
  mkdir -p "$ev_dir/logs" "$ev_dir/tamper"
  echo summary > "$ev_dir/summary.json"; echo findings > "$ev_dir/tamper/findings.json"; echo log > "$ev_dir/logs/wiring-bats.log"
  before="$(cd "$ev_dir" && find . -type f | sort | xargs sha256sum)"
  repeat
  [ "$status" -eq 0 ]
  printf '%s\n' --tap --filter "$R_FILTER" tests/arb/r.bats > "$T/argv.want"
  for i in $(seq 1 20); do
    cmp "$T/argv.want" "$T/argv$i"
    cmp "$WORK/tests/arb/r.bats" "$T/suite$i"
  done
  [ ! -e "$T/argv21" ]
  [ "$(grep -c '|bats|--tap|--filter|' "$T/runner.log")" = 20 ]
  [ "$(wc -l < "$T/runner.log")" -eq 20 ]
  [ ! -e "$T/dirty.log" ]
  [ -z "$(calls go)" ]
  [ "$output" = "$(cat "$(REPEAT_JSON)")" ]
  [ "$(counts)" = "20 20 18 2 0" ]
  ph="$(sha256_of "$T/plan.md")"
  jq -e --arg b "$BASE" --arg p "$ph" --arg n "$R_TITLE" '.head_sha == $b and .base_sha == $b and .run_id == "run-0001"
    and .plan_sha256 == $p and .runner == "custom" and .root == {dir: "tests/arb/r.bats", name: $n}' "$(REPEAT_JSON)"
  keys="$(jq -c keys_unsorted "$(REPEAT_JSON)")"
  [ "$keys" = '["head_sha","base_sha","run_id","runner","plan_sha256","root","count","complete","passed","failed","incomplete","semaphore_wait_seconds"]' ]
  rm "$(REPEAT_JSON)"
  [ "$(cd "$ev_dir" && find . -type f | sort | xargs sha256sum)" = "$before" ]
}

@test "bats repeat needs one complete result" {
  local n="$R_TITLE"
  bats_repeat_setup; all_taps
  tap 1 0 1..1 "ok 1 $n # skip not here"
  tap 2 0 1..0
  tap 3 0 1..1 "ok 1 $R_LONGER"
  tap 4 0 1..1 "ok 1 $n" "ok 2 $n"
  tap 5 0 "ok 1 $n"
  tap 6 0 1..1 1..1 "ok 1 $n"
  tap 7 0 1..1
  tap 8 1 1..1 "ok 1 $n"
  tap 9 0 1..1 "not ok 1 $n"
  tap 10 126 1..1 "not ok 1 $n"
  tap 11 0 1..1 "ok 1 $n" 'Bail out!'
  tap 12 0 1..1 "ok 1 $n" 'stray output'
  printf '1..1\nok 1 %s' "$n" > "$T/tap13"
  tap 14 0
  tap 15 0 '# early' 1..1 "ok 1 $n"
  tap 16 1 1..1 "not ok 1 $n # skip"
  tap 17 0 1..1 "ok 1 $n" '# a diagnostic of a passing test'
  tap_fail 18
  tap 19 2 1..1 "not ok 1 $n"
  tap 20 0 1..2 "ok 1 $n"
  repeat
  [ "$status" -eq 0 ]
  # Run 17 passes and 18 fails; the other 18 are incomplete.
  [ "$(counts)" = "20 2 1 1 18" ]
}

@test "bats repeat uses the approved kind" {
  local i
  bats_repeat_setup; all_taps; record_go_args
  repeat '. + {race: true, root_tests: [{dir: "domain/thing", name: "TestRoot"}]}
    | .slice += {race: true, root_tests: [{dir: "domain/thing", name: "TestRoot", kind: "go"}]}'
  [ "$status" -eq 0 ]
  [ "$(j .passed)" = 20 ]
  [ "$(j 'has("race")')" = false ]
  [ "$(j .root.dir)" = tests/arb/r.bats ]
  [ ! -e "$T/goargs" ]
  # A Go record whose package directory ends in .bats is still Go.
  ROOTS='[{"dir":"domain/x.bats","name":"TestRoot"}]'
  REC='. + {test_defect: true, test_file: "domain/x.bats/x_test.go"}'
  for i in $(seq 1 20); do
    { ev domain/x.bats TestRoot run; ev domain/x.bats TestRoot pass; ev domain/x.bats - pass; } > "$T/rerun$i.json"
  done
  rm "$T/bats.n" "$T"/argv*
  repeat
  [ "$status" -eq 0 ]
  [ "$(j .passed)" = 20 ]
  [ "$(grep -c 'example.com/m/domain/x.bats$' "$T/goargs")" = 20 ]
  [ ! -e "$T/bats.n" ]
}

@test "bats repeat refuses race and missing semaphore" {
  bats_repeat_setup; all_taps
  REC="$REC"' | .race = true'
  repeat
  [ "$status" -eq 3 ]
  [[ "$stderr" == *"race"* ]]
  [ ! -e "$(REPEAT_JSON)" ] && [ ! -e "$T/bats.n" ]
  REC="$REC"' | .race = false'
  unset ARB_TEST_SEM_LIMIT
  repeat '. + {test_sem_limit: 2}'
  [ "$status" -eq 3 ]
  [[ "$stderr" == *"ARB_TEST_SEM_LIMIT"* ]]
  [ ! -e "$(REPEAT_JSON)" ] && [ ! -e "$T/bats.n" ]
  : > "$T/not-a-dir"
  ARB_TEST_SEM_LIMIT=1 ARB_TEST_SEM="$T/not-a-dir" repeat
  [ "$status" -eq 0 ]
  [ "$(counts)" = "20 0 0 0 20" ]
  [ ! -e "$T/bats.n" ]
}

# --- decision 0120 (DR-049; 0116): bats root tests and path entry points

# bats_slice: a gate script, its bats suite, and a plan naming the suite's
# test as the root and the script as the entry point. The bats stub answers a
# --filter run (the wiring gate running the root alone) with $TAP_ROOT.
bats_slice() {
  mkdir -p "$WORK/tests/arb" "$WORK/scripts/arb/lib"
  printf '#!/bin/sh\necho gate\n' > "$WORK/scripts/arb/lib/gate.sh"
  printf '%s\n' '#!/usr/bin/env bats' '' '@test "the gate refuses: a missing file" {' '  # the comment names nothing' '  run "$ROOT/scripts/arb/lib/gate.sh" --x' '  [ "$status" -eq 1 ]' '}' '' '@test "another test" {' '  run "$ROOT/scripts/arb/lib/gate.sh"' '}' > "$WORK/tests/arb/gate.bats"
  change
  ROOTS='[{"dir":"tests/arb/gate.bats","name":"the gate refuses: a missing file","kind":"bats"}]'
  ENTRY=scripts/arb/lib/gate.sh
  export TAP_ROOT="${TAP_ROOT-$(printf '1..1\nok 1 the gate refuses: a missing file')}"
  stub bats 'case "$*" in *--filter*) printf "%s\n" "$TAP_ROOT" ;; esac; exit "$BATS_RC"'
}

# root_body <lines...>: replace gate.bats with the root test made of <lines>.
root_body() {
  { printf '%s\n' '#!/usr/bin/env bats' '' '@test "the gate refuses: a missing file" {'; printf '%s\n' "$@"; printf '}\n'; } > "$WORK/tests/arb/gate.bats"
  change
}

@test "0120 wiring: a bats root test that passed alone and names the entry path passes" {
  bats_slice
  gates
  [ "$(gs wiring)" = pass ]
  [[ "$(calls bats)" == *"--tap --filter ^the gate refuses: a missing file\$ tests/arb/gate.bats"* ]]
}

@test "0120 wiring: a bats root test the filtered run does not find fails" {
  export TAP_ROOT='1..0'; bats_slice
  gates
  [ "$(gs wiring)" = fail ]
  [[ "$(gd wiring)" == *"did not run alone"* ]]
}

@test "0120 wiring: a bats root test that failed or was skipped fails" {
  export TAP_ROOT="$(printf '1..1\nnot ok 1 the gate refuses: a missing file')"; bats_slice
  BATS_RC=1 gates
  [ "$(gs wiring)" = fail ]
  export TAP_ROOT="$(printf '1..1\nok 1 the gate refuses: a missing file # skip not here')"
  gates
  [ "$(gs wiring)" = fail ]
}

@test "0120 wiring: extra TAP lines around the root's result fail (a forged result)" {
  export TAP_ROOT="$(printf '1..1\nok 1 the gate refuses: a missing file\n# ok 1 the gate refuses: a missing file # skip')"; bats_slice
  gates
  [ "$(gs wiring)" = fail ]
  [[ "$(gd wiring)" == *"did not run alone"* ]]
  grep -qF '# ok 1 the gate refuses: a missing file # skip' "$(evidence)/logs/wiring-bats.log"
}

@test "0120 wiring: a bats root whose body names the path only in a comment fails" {
  bats_slice
  for body in '  # run scripts/arb/lib/gate.sh' '# run scripts/arb/lib/gate.sh' '  true;# scripts/arb/lib/gate.sh' '  true # scripts/arb/lib/gate.sh'; do
    root_body "$body" '  run true'
    gates
    [ "$(gs wiring)" = fail ]
    [[ "$(gd wiring)" == *"does not name the entry path"* ]]
  done
}

@test "0120 wiring: a longer path containing the entry path does not count" {
  bats_slice
  for body in '  run "$ROOT/scripts/arb/lib/gate.sh.bak"' '  run sh "$ROOT/scripts/arb/lib/gate.sh".bak' '  run sh x/scripts/arb/lib/gate.sh-old' '  run sh "$ROOT/scripts/arb/lib/gate.sh backup"' '  run sh "$ROOT/old scripts/arb/lib/gate.sh"' '  run sh "x"scripts/arb/lib/gate.sh'; do
    root_body "$body"
    gates
    [ "$(gs wiring)" = fail ]
  done
}

@test "0120 wiring: a closing '} # end' still ends the root's body" {
  bats_slice
  { printf '%s\n' '@test "the gate refuses: a missing file" {' '  run "$ROOT/scripts/arb/lib/gate.sh"' '} # end'; } > "$WORK/tests/arb/gate.bats"; change
  gates
  [ "$(gs wiring)" = pass ]
}

@test "0120 wiring: a root body that runs into the next test fails" {
  bats_slice
  printf '%s\n' '@test "the gate refuses: a missing file" {' '  run true' '  }' '@test "other" {' '  run "$ROOT/scripts/arb/lib/gate.sh"' '}' > "$WORK/tests/arb/gate.bats"; change
  gates
  [ "$(gs wiring)" = fail ]
  [[ "$(gd wiring)" == *"is not one plain @test block"* ]]
}

@test "0120 wiring: a root test defined twice fails" {
  bats_slice
  printf '%s\n' 'if false; then' '@test "the gate refuses: a missing file" {' '  run "$ROOT/scripts/arb/lib/gate.sh"' '}' 'fi' '@test "the gate refuses: a missing file" {' '  run true' '}' > "$WORK/tests/arb/gate.bats"; change
  gates
  [ "$(gs wiring)" = fail ]
  [[ "$(gd wiring)" == *"is not one plain @test block"* ]]
}

@test "0120 wiring: a root test name is compared literally (no escape processing)" {
  bats_slice
  ROOTS='[{"dir":"tests/arb/gate.bats","name":"the \\147ate refuses: a missing file","kind":"bats"}]'
  export TAP_ROOT="$(printf '1..1\nok 1 the gate refuses: a missing file')"
  gates
  [ "$(gs wiring)" = fail ]
}

@test "0120 wiring: an entry path missing at the head fails" {
  bats_slice
  ENTRY=scripts/arb/lib/nope.sh
  root_body '  run "$ROOT/scripts/arb/lib/nope.sh"'
  gates
  [ "$(gs wiring)" = fail ]
  [[ "$(gd wiring)" == *"is not a regular file"* ]]
}

@test "0120 wiring: an entry path that is a symlink or a directory fails" {
  bats_slice
  rm "$WORK/scripts/arb/lib/gate.sh"; ln -s other.sh "$WORK/scripts/arb/lib/gate.sh"; change
  gates
  [ "$(gs wiring)" = fail ]
  [[ "$(gd wiring)" == *"is not a regular file"* ]]
  rm "$WORK/scripts/arb/lib/gate.sh"; mkdir "$WORK/scripts/arb/lib/gate.sh"; printf x > "$WORK/scripts/arb/lib/gate.sh/f"; change
  gates
  [ "$(gs wiring)" = fail ]
}

@test "0120 wiring: a bats root runs even when the change is outside samples/, scripts/ and tests/" {
  bats_slice
  mkdir -p "$WORK/.github/workflows"; printf 'a: 1\n' > "$WORK/.github/workflows/x.yml"
  root_body '  run grep -q a: "$ROOT/.github/workflows/x.yml"'
  set_base
  printf 'a: 2\n' > "$WORK/.github/workflows/x.yml"; change
  ENTRY=.github/workflows/x.yml
  gates
  [ "$(gs scripts)" = skipped ]
  [ "$(gs wiring)" = pass ]
  [[ "$(calls bats)" == *"--filter"* ]]
}

@test "0120 wiring: a bats root test with a Name entry point fails" {
  bats_slice
  ENTRY=A
  gates
  [ "$(gs wiring)" = fail ]
  [[ "$(gd wiring)" == *"a bats root test needs a path entry point"* ]]
}

@test "0120 wiring: a Go root in a directory named *.bats stays a Go root" {
  touch_go
  ROOTS='[{"dir":"domain/thing.bats","name":"TestRoot"}]'
  gates
  [ "$(gs wiring)" = fail ]
  [[ "$(gd wiring)" == *"absent in example.com/m/domain/thing.bats"* ]]
}

@test "0120 wiring: a bats root exits nonzero despite a clean result line fails" {
  bats_slice
  BATS_RC=1 gates
  [ "$(gs wiring)" = fail ]
  [[ "$(gd wiring)" == *"bats exited 1"* ]]
}

@test "0120 wiring: a Go root test with a path entry point fails" {
  touch_go
  ENTRY=domain/thing/thing.go
  gates
  [ "$(gs wiring)" = fail ]
  [[ "$(gd wiring)" == *"a path entry point needs a bats root test"* ]]
}

@test "0120 wiring: a root body closed early by an indented brace, then a helper, fails" {
  bats_slice
  printf '%s\n' '@test "the gate refuses: a missing file" {' '  true' '  }' 'helper() {' '  run "$ROOT/scripts/arb/lib/gate.sh"' '}' > "$WORK/tests/arb/gate.bats"; change
  gates
  [ "$(gs wiring)" = fail ]
  [[ "$(gd wiring)" == *"is not one plain @test block"* ]]
}

@test "0120 wiring: a second definition in another spelling fails" {
  bats_slice
  printf '%s\n' '@test "the gate refuses: a missing file" {' '  run "$ROOT/scripts/arb/lib/gate.sh"' '}' '@test   "the gate refuses: a missing file" {' '  true' '}' > "$WORK/tests/arb/gate.bats"; change
  gates
  [ "$(gs wiring)" = fail ]
  [[ "$(gd wiring)" == *"is not one plain @test block"* ]]
}

@test "0120 wiring: a failed root's TAP stays out of the summary" {
  export TAP_ROOT="$(printf '1..1\nnot ok 1 the gate refuses: a missing file\n# token=ghp_%s' "$(printf 'a%.0s' $(seq 1 36))")"; bats_slice
  BATS_RC=1 gates
  [ "$(gs wiring)" = fail ]
  grep -qF '# token=ghp_aaaa' "$(evidence)/logs/wiring-bats.log"
  [[ "$(gd wiring)" != *ghp_* ]]
  [[ "$(gd wiring)" == *"logs/wiring-bats.log"* ]]
}

@test "0120 wiring: a root defined once but not in the plain form fails" {
  bats_slice
  printf '%s\n' '@test   "the gate refuses: a missing file" {' '  run "$ROOT/scripts/arb/lib/gate.sh"' '}' > "$WORK/tests/arb/gate.bats"; change
  gates
  [ "$(gs wiring)" = fail ]
  [[ "$(gd wiring)" == *"is not one plain @test block"* ]]
}

@test "0120 wiring: a lone indented brace inside the root's body fails" {
  bats_slice
  printf '%s\n' '@test "the gate refuses: a missing file" {' '  true' '  }' '  run "$ROOT/scripts/arb/lib/gate.sh"' '}' > "$WORK/tests/arb/gate.bats"; change
  gates
  [ "$(gs wiring)" = fail ]
  [[ "$(gd wiring)" == *"is not one plain @test block"* ]]
}

@test "0120 wiring: a function defined inside the root's body fails" {
  bats_slice
  printf '%s\n' '@test "the gate refuses: a missing file" {' '  helper() { run "$ROOT/scripts/arb/lib/gate.sh"; }' '  true' '}' > "$WORK/tests/arb/gate.bats"; change
  gates
  [ "$(gs wiring)" = fail ]
  [[ "$(gd wiring)" == *"is not one plain @test block"* ]]
}

@test "0120 wiring: a root closed early by a trailing brace, then a function helper, fails" {
  bats_slice
  printf '%s\n' '@test "the gate refuses: a missing file" {' '  true; }' 'function helper {' '  run "$ROOT/scripts/arb/lib/gate.sh"' '}' > "$WORK/tests/arb/gate.bats"; change
  gates
  [ "$(gs wiring)" = fail ]
  [[ "$(gd wiring)" == *"is not one plain @test block"* ]]
}

@test "0120 wiring: a carriage return anywhere in the suite fails" {
  bats_slice
  printf '@test "the gate refuses: a missing file" {\n  run "$ROOT/scripts/arb/lib/gate.sh"\n}\n@test "the gate refuses: a missing\rfile" {\n  true\n}\n' > "$WORK/tests/arb/gate.bats"; change
  gates
  [ "$(gs wiring)" = fail ]
  [[ "$(gd wiring)" == *"is not one plain @test block"* ]]
}

@test "0120 wiring: the path is found inside quotes after a slash or the quote" {
  bats_slice
  for body in '  run sh "scripts/arb/lib/gate.sh"' "  run sh '\$ROOT/scripts/arb/lib/gate.sh' --x" '  run scripts/arb/lib/gate.sh'; do
    root_body "$body"
    gates
    [ "$(gs wiring)" = pass ]
  done
}

@test "0120 wiring: a stray closing brace mid-body fails even without a helper" {
  bats_slice
  printf '%s\n' '@test "the gate refuses: a missing file" {' '  true; }' '  run "$ROOT/scripts/arb/lib/gate.sh"' '}' > "$WORK/tests/arb/gate.bats"; change
  gates
  [ "$(gs wiring)" = fail ]
  [[ "$(gd wiring)" == *"is not one plain @test block"* ]]
}

@test "0120 wiring: a function with a subshell body inside the root fails" {
  bats_slice
  for def in '  function helper ( run "$ROOT/scripts/arb/lib/gate.sh" )' '  helper() ( run "$ROOT/scripts/arb/lib/gate.sh" )'; do
    printf '%s\n' '@test "the gate refuses: a missing file" {' "$def" '  true' '}' > "$WORK/tests/arb/gate.bats"; change
    gates
    [ "$(gs wiring)" = fail ]
    [[ "$(gd wiring)" == *"is not one plain @test block"* ]]
  done
}

@test "0120 wiring: a brace token followed by an operator ends the root early, and fails" {
  bats_slice
  for l in '  true; };' '  true; } >/dev/null'; do
    printf '%s\n' '@test "the gate refuses: a missing file" {' "$l" '  run "$ROOT/scripts/arb/lib/gate.sh"' '}' > "$WORK/tests/arb/gate.bats"; change
    gates
    [ "$(gs wiring)" = fail ]
  done
}

@test "0120 wiring: a function defined after a separator or with spaced parentheses fails" {
  bats_slice
  for def in '  helper( ) ( run "$ROOT/scripts/arb/lib/gate.sh" )' '  true; helper() ( run "$ROOT/scripts/arb/lib/gate.sh" )'; do
    printf '%s\n' '@test "the gate refuses: a missing file" {' "$def" '  true' '}' > "$WORK/tests/arb/gate.bats"; change
    gates
    [ "$(gs wiring)" = fail ]
  done
}

@test "0120 wiring: a NUL byte in the suite fails" {
  bats_slice
  printf '@test "the gate refuses: a missing file" {\n  \000# run "$ROOT/scripts/arb/lib/gate.sh"\n  run "$ROOT/scripts/arb/lib/gate.sh"\n}\n' > "$WORK/tests/arb/gate.bats"; change
  gates
  [ "$(gs wiring)" = fail ]
  [[ "$(gd wiring)" == *"is not one plain @test block"* ]]
}

@test "0120 wiring: a hand-written test_ function anywhere in the suite fails" {
  bats_slice
  printf '%s\n' '@test "the gate refuses: a missing file" {' '  run "$ROOT/scripts/arb/lib/gate.sh"' '}' "$(printf 'test%sthe_gate() { true; }' _)" > "$WORK/tests/arb/gate.bats"; change
  gates
  [ "$(gs wiring)" = fail ]
  [[ "$(gd wiring)" == *"is not one plain @test block"* ]]
}

@test "0120 wiring: a quoted path glued to a longer prefix does not count" {
  bats_slice
  root_body '  run sh old"scripts/arb/lib/gate.sh"'
  gates
  [ "$(gs wiring)" = fail ]
}

@test "0120 wiring: a test_ function defined inside a case arm fails; a python fixture string does not" {
  bats_slice
  fn="$(printf 'test%sthe_gate' _)"
  for def in "  darwin*) $fn() { true; } ;;" "  linux*) $fn() [[ -d / ]] ;;" "  *) $fn() # the helper"; do
    printf '%s\n' '@test "the gate refuses: a missing file" {' '  run "$ROOT/scripts/arb/lib/gate.sh"' '}' 'case "$OSTYPE" in' "$def" 'esac' > "$WORK/tests/arb/gate.bats"; change
    gates
    [ "$(gs wiring)" = fail ]
  done
  gates
  [ "$(gs wiring)" = fail ]
  [[ "$(gd wiring)" == *"is not one plain @test block"* ]]
  printf '%s\n' '@test "the gate refuses: a missing file" {' '  run "$ROOT/scripts/arb/lib/gate.sh"' '}' '@test "other" {' "  printf 'def test_a():\n' > x.py" '}' > "$WORK/tests/arb/gate.bats"; change
  gates
  [ "$(gs wiring)" = pass ]
}

@test "bats repeat counts a missing runner as incomplete" {
  bats_repeat_setup; all_taps
  export ARB_GATE_RUNNER="$T/no-such-runner.sh"
  repeat
  [ "$status" -eq 0 ]
  [ "$(counts)" = "20 0 0 0 20" ]
  [ ! -e "$T/bats.n" ]
}

@test "bats repeat counts a missing bats as incomplete" {
  bats_repeat_setup; all_taps
  rm "$T/stubs/bats"
  repeat
  [ "$status" -eq 0 ]
  [ "$(counts)" = "20 0 0 0 20" ]
  [ ! -e "$T/bats.n" ]
}

@test "bats repeat accepts only JSON true as a race setting" {
  local v
  bats_repeat_setup; all_taps
  for v in '"true"' '"-race"' 1 null '[true]' '{}'; do
    REC="$REC"' | .race = '"$v"
    rm -f "$T/bats.n"
    repeat
    [ "$status" -eq 0 ]
    [ "$(j 'has("race")')" = false ]
    [ "$(j .passed)" = 20 ]
    [ "$(cat "$T/bats.n")" = 20 ]
  done
}

# --- Reuse of a passing gate (decision 0166, item 1) -----------------------

# rsnap <run> [plan]: the stdin of <run>: the same work tree and commit, with
# the run's own approval of <plan> (default $T/plan.md).
rsnap() {
  local ph
  ph="$(approve_plan "${2:-$T/plan.md}" "$BASE" "$(jq -nc --argjson sc "$SCOPE" --argjson roots "$ROOTS" --arg e "$ENTRY" \
    '{scope_paths:$sc, root_tests:$roots, entry_point:$e}' | jq -c "${REC:-.}")" "$1")"
  jq -nc --arg w "${RWORK:-$WORK}" --arg ws "${RWS:-$WS}" --arg b "$BASE" --arg u "file://$T/origin.git" --arg ph "$ph" --arg r "$1" \
    '{init: {work_dir:$w, workspace:$ws, base_sha:$b, target:"main", branch:"arb/x", run_id:$r, repo_url:$u},
      slice: {plan_sha256:$ph}}'
}

@test "reuse returns the passing gate evidence across runs" {
  container_engine
  printf '%s\n' '---' 'slice: s' '---' '## Task 1: a' '- [ ] do it' > "$T/plan.md"
  sed 's/^- \[ \]/- [x]/' "$T/plan.md" > "$T/ticked.md"
  printf '\n// a judgeable change\n' >> "$WORK/go.mod"
  touch_go
  head="$(head_sha)"
  mkdir -p "$T/ws2"
  git clone -q "$WORK" "$T/ws2/work"
  first="$(rsnap run-0001)"
  second="$(RWORK="$T/ws2/work" RWS="$T/ws2" rsnap run-0002 "$T/ticked.md")"

  run --separate-stderr sh "$BATS_TEST_DIRNAME/../../scripts/arb/lib/gates.sh" --init-key init --slice-key slice --shared-gate "$SHARED" <<< "$first"
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = pass ]
  [ "$(j .head_sha)" = "$head" ]
  [ "$(j .judge_required)" = true ]
  gates_were="$(j .gates)"
  grep -q '^go build' "$T/stub.log"
  grep -q '^go test' "$T/stub.log"
  jq '{r: {rulings: [.findings[] | select(.judgeable) | {id, legitimate: true}]}}' "$(evidence)/tamper/findings.json" > "$T/rulings"
  ruled="$(jq -c --slurpfile r "$T/rulings" '. + $r[0]' <<< "$first")"
  run_lib gates.sh "$ruled" --init-key init --record-judge --judge-key r --doer-family openai --judge-family anthropic
  [ "$(j .verdict)" = pass ]

  runs="$(container_runs)"
  run --separate-stderr sh "$BATS_TEST_DIRNAME/../../scripts/arb/lib/gates.sh" --init-key init --slice-key slice --shared-gate "$SHARED" <<< "$second"
  [ "$status" -eq 0 ]
  [ "$(container_runs)" = "$runs" ]
  got="$T/trusted/evidence/run-0002/$head"
  [ "$output" = "$(cat "$got/summary.json")" ]
  [ "$(j .verdict)" = pass ]
  [ "$(j .partial)" = false ]
  [ "$(j .gates)" = "$gates_were" ]
  [ "$(j .run_id)" = run-0002 ]
  [ "$(j .evidence_dir)" = "$got" ]
  [ "$(j .plan_sha256)" = "$(sha256_of "$T/ticked.md")" ]
  [ "$(j .reused_from)" = run-0001 ]
  [ "$(j .judge_required)" = true ]
  [ "$(jq -c .findings "$got/tamper/findings.json")" = "$(jq -c .findings "$(evidence)/tamper/findings.json")" ]
  [ "$(jq -r .plan_sha256 "$got/tamper/findings.json")" = "$(sha256_of "$T/ticked.md")" ]
  [ ! -e "$got/judge.json" ]
}

# reuse_setup: a passing commit, checked for run-0001 through the container
# runner, so an identical check is a reuse.
reuse_setup() {
  container_engine
  touch_go
  seed
}
# rg <run> [args...]: the full gate for <run>, with $RIN (jq) on its stdin.
rg() { run_lib gates.sh "$(rsnap "$1" | jq -c "${RIN:-.}")" --init-key init --slice-key slice --shared-gate "${RSHARED:-$SHARED}" "${@:2}"; }
seed() {
  rg run-0001
  [ "$(j .verdict)" = pass ]
  [ "$(j 'has("reused_from")')" = false ]
}
# probe [args...]: "hit" when run-0009 is given the pass, "miss" when it
# starts gate work (stopped at its first container, so nothing is stored).
probe() {
  rm -f "$T/probed"; : > "$T/probe"
  rg run-0009 "$@"
  rm -f "$T/probe"
  if [ -e "$T/probed" ]; then echo miss
  elif [ "$status" -eq 0 ] && [ "$(j 'has("reused_from")')" = true ]; then echo hit
  else echo "neither: $status $stderr"; fi
}
# is <hit|miss> <what>: probe, with a name for the failing row.
is() {
  local got; got="$(probe "${@:3}")"
  [ "$got" = "$1" ] || { echo "$2: $got, not $1"; return 1; }
}

@test "reuse checks every trusted gate helper" {
  cp -R "$LIB" "$T/lib"
  LIB="$T/lib"
  reuse_setup
  is hit "nothing changed"
  local f
  for f in "$T"/lib/gates.sh "$T"/lib/trust.sh "$T"/lib/risk.sh "$T"/lib/tamper-gate.sh "$T"/lib/gate-container.sh \
           "$T"/lib/gate-reaper.sh "$T"/lib/gate-seccomp.json "$T"/lib/shell-suites.sh "$SHARED" "$T/image.id"; do
    cp "$f" "$T/keep"
    if [ "$f" = "$T/image.id" ]; then printf 'sha256:%064d\n' 2 > "$f"; else printf '\n' >> "$f"; fi
    is miss "$f"
    cp "$T/keep" "$f"
  done
  # An id that is not one: nothing to bind the pass to.
  echo latest > "$T/image.id"
  is miss "no image id"
  printf 'sha256:%064d\n' 1 > "$T/image.id"
  is hit "all restored"

  # The shared gate from the target branch: the same bytes, then others.
  git clone -q "$T/origin.git" "$T/tgt"
  mkdir -p "$T/tgt/samples/_lib"
  cp "$SHARED" "$T/tgt/samples/_lib/tamper-gate.sh"
  git -C "$T/tgt" add -A; git -C "$T/tgt" commit -q -m gate; git -C "$T/tgt" push -q origin HEAD:main
  RSHARED=@target is hit "the target's identical shared gate"
  printf '\n' >> "$T/tgt/samples/_lib/tamper-gate.sh"
  git -C "$T/tgt" commit -q -am gate2; git -C "$T/tgt" push -q origin HEAD:main
  RSHARED=@target is miss "the target's changed shared gate"

  # A helper that cannot be read: the ordinary failure, not an old pass.
  rm "$T/lib/gate-seccomp.json"
  rg run-0009
  [[ "$(gd build)" == *"seccomp profile missing"* ]]
}

@test "reuse names a pass by the tools that ran, not those installed when it ended" {
  cp -R "$LIB" "$T/lib"; cp -R "$LIB" "$T/lib.keep"; cp "$SHARED" "$T/shared.keep"
  LIB="$T/lib"
  container_engine
  touch_go
  # Both tamper gates, which run last, change at the producer's first
  # container; the changed ones leave a mark when they run.
  cat > "$T/runhook" <<S
#!/bin/sh
rm "$T/runhook"
sed -i '2i : > "$T/changed-lib-ran"' "$T/lib/tamper-gate.sh"
sed -i '2i : > "$T/changed-shared-ran"' "$SHARED"
S
  chmod +x "$T/runhook"
  seed
  [ ! -e "$T/runhook" ]
  [ ! -e "$T/changed-lib-ran" ]
  [ ! -e "$T/changed-shared-ran" ]
  is miss "the changed tools"
  cp "$T/lib.keep/tamper-gate.sh" "$T/lib/tamper-gate.sh"; cp "$T/shared.keep" "$SHARED"
  is hit "the tools that ran"
  # No run leaves its copy of the tools behind.
  [ -z "$(ls -A "$T/trusted/pins")" ]
}

@test "reuse checks both commits and the current gate requirements" {
  unset LC_ALL
  reuse_setup
  cp "$T/stubs/docker" "$T/stubs/podman"
  local v
  for v in ARB_GO_TEST_TIMEOUT=31m ARB_RACE_TEST_TIMEOUT=121m ARB_RACE_SHARDS=4 ARB_RACE_SHARD_MIN_TESTS=199 \
           ARB_TEST_SEM_LIMIT=3 ARB_TEST_SEM_TIMEOUT=9 ARB_GATE_MEMORY=8g ARB_GATE_CPUS=2 \
           ARB_BASELINE_OS=darwin ARB_GATE_ENGINE=podman LC_ALL=POSIX \
           "ARB_GATE_GOMODCACHE=$T/home" "ARB_GATE_NPM_CACHE=$T/home"; do
    mkdir -p "$T/home"
    export "${v?}"
    is miss "$v"
    unset "${v%%=*}"
  done
  RIN='.tier = "R3"' is miss "a higher tier"
  RIN='.named_tests = "TestAbsent"' is miss "a named test"
  SCOPE='["domain/thing/"]' is miss "another scope"
  ROOTS='[{"dir":"domain/thing","name":"TestA"}]' is miss "another root test"
  ENTRY=B is miss "another entry point"
  REC='. + {test_defect: true, test_file: "domain/thing/thing_test.go"}' is miss "a test-defect record"
  REC='. + {race: true}' is miss "a race record"
  printf -- '- [ ] ARB-ALLOW delete-test domain/thing:TestA\n' > "$T/plan.md"
  is miss "another plan"
  : > "$T/plan.md"
  is miss "a part run" --only build,go-tests,race,dashboard,embedded-dist,scripts,format,layering,sqlc,secrets,tamper,wiring
  is hit "nothing changed"

  # What refuses a fresh run refuses before any reuse.
  RIN='.slice.plan_sha256 = "'"$(printf '%064d' 7)"'"' rg run-0009
  [[ "$(gd wiring)" == *"no approved plan"* ]]
  echo stray > "$WORK/stray.txt"
  rg run-0009
  [ "$status" -eq 3 ]
  rm "$WORK/stray.txt"
  local base="$BASE"
  BASE="$(head_sha)" rg run-0009
  [ "$status" -eq 3 ]

  # Another head; then the same head with a moved base (the target took the
  # first commit of the branch).
  printf 'package thing\n\nfunc A() int { return 3 }\n' > "$WORK/domain/thing/thing.go"; change
  is miss "another head"
  seed
  BASE="$(git -C "$WORK" rev-parse HEAD^)"
  git -C "$WORK" push -q "$T/origin.git" "$BASE:main"
  is miss "another base"
}

@test "a pass without the race gate is none for a tier that adds it" {
  container_engine
  SCOPE='["docs/"]'
  mkdir -p "$WORK/docs"
  printf 'package docs\n' > "$WORK/docs/x.go"; change
  seed
  [ "$(gs race)" = skipped ]
  is hit "R1 again"
  RIN='.tier = "R2"' is miss "R2"
}

@test "a part run stores no pass" {
  container_engine
  touch_go
  rg run-0001 --only tamper,go-tests
  [ "$(j .verdict)" = partial ]
  [ ! -e "$T/trusted/reuse" ]
}

@test "reuse takes a pass whose change reaches every package, one it did not touch included" {
  container_engine
  local f row
  mkdir -p "$WORK/domain/gone" "$WORK/domain/other"
  printf 'package gone\n' > "$WORK/domain/gone/a.go"
  printf 'package other\n' > "$WORK/domain/other/a.go"
  change; set_base
  echo example.com/m/domain/other >> "$T/pkgs.txt"
  for f in base head race race-base; do { ev domain/other TestO pass; ev domain/other - pass; } >> "$T/$f.json"; done
  for row in "a module change" "a removed package"; do
    git -C "$WORK" checkout -q --detach "$BASE"
    if [ "$row" = "a module change" ]; then printf '\n// more\n' >> "$WORK/go.mod"
    else git -C "$WORK" rm -q -r domain/gone; fi
    change "$row"
    RIN='.tier = "R2"' seed
    [ "$(jq -r .match.race "$(record)")" = all ]
    RIN='.tier = "R2"' is hit "$row"
  done
}

@test "a package list that fails part way fails the gate and stores nothing" {
  container_engine
  local f row
  mkdir -p "$WORK/domain/other"
  printf 'package other\n' > "$WORK/domain/other/a.go"
  change; set_base
  echo example.com/m/domain/other >> "$T/pkgs.txt"
  for f in base head race race-base; do { ev domain/other TestO pass; ev domain/other - pass; } >> "$T/$f.json"; done
  printf '\n// more\n' >> "$WORK/go.mod"; change
  RIN='.tier = "R2"' seed
  rm -rf "$T/trusted/reuse"
  # $CUT: the one command that prints its first line, then fails.
  for f in awk grep; do
    cat > "$T/stubs/$f" <<S
#!/bin/sh
case "\$CUT:\$*" in awk:*'print "./" substr'*/head.pkgs|grep:-v*/head.pkgs.raw) "$T/bin/$f" "\$@" | head -n 1; exit 2 ;; esac
exec "$T/bin/$f" "\$@"
S
    chmod +x "$T/stubs/$f"
  done
  export CUT
  while IFS='|' read -r CUT row; do
    RIN='.tier = "R2"' rg run-0002
    [[ "$(gd race)" == *"$row"* ]] || { echo "$CUT: $(gd race)"; false; }
    [ "$(gs race)" = fail ]
    [ ! -e "$T/trusted/reuse" ]
  done <<'ROWS'
awk|cannot list the packages to race
grep|cannot read the packages go list printed
ROWS
}

@test "a selection that fails ends the gate: nothing passes and nothing is stored" {
  container_engine
  printf 'package x\n\nvar X = 1\n' > "$WORK/adapter/x/x.go"
  printf '#!/bin/sh\necho more\n' > "$WORK/samples/s/x.sh"
  touch_go
  # $CUT: the grep that prints its first line, if it prints, then fails.
  cat > "$T/stubs/grep" <<S
#!/bin/sh
case "\$1 \$2" in "\$CUT") "$T/bin/grep" "\$@" | head -n 1; exit 2 ;; esac
exec "$T/bin/grep" "\$@"
S
  chmod +x "$T/stubs/grep"
  export CUT
  while IFS= read -r CUT; do
    rg run-0002
    [ "$status" -eq 2 ] || { echo "$CUT: $status $output"; false; }
    [[ "$stderr" == *"cannot select what to check"* ]]
    [ ! -e "$T/trusted/evidence/run-0002/$(head_sha)/summary.json" ]
    [ ! -e "$T/trusted/reuse" ]
  done <<'ROWS'
-E \.go$
-qE ^(samples/|scripts/|tests/)
ROWS
}

@test "a selection that cannot be written ends the gate: a stray generated file never passes" {
  container_engine
  local f
  echo example.com/m/adapter/sqlite/generated >> "$T/pkgs.txt"
  for f in base head race race-base; do ev adapter/sqlite/generated - pass >> "$T/$f.json"; done
  printf 'package generated\n\nvar X = 1\n' > "$WORK/adapter/sqlite/generated/other.sql.go"; change
  export TMPDIR="$T/tmpd"
  mkdir "$TMPDIR"
  # sed: just before the stray files are listed, their list cannot be created.
  cat > "$T/stubs/sed" <<S
#!/bin/sh
case "\$2" in *adapter/sqlite/queries/*) for d in "$TMPDIR"/tmp.*; do [ ! -d "\$d/run" ] || ln -s "$T/none/x" "\$d/gen.bad"; done ;; esac
exec "$T/bin/sed" "\$@"
S
  chmod +x "$T/stubs/sed"
  rg run-0002
  [ "$status" -eq 2 ]
  [[ "$stderr" == *"cannot write what to check"* ]]
  [ ! -e "$T/trusted/reuse" ]
}

@test "a package directory that cannot be looked up ends the gate" {
  container_engine
  # A removed directory git could read as pathspec magic is only absent.
  local d
  for d in ':!old' ':domain'; do
    mkdir "$WORK/$d"
    printf 'package old\n' > "$WORK/$d/x.go"; change; set_base
    rm -r "${WORK:?}/$d"; change
    RIN='.tier = "R2"' rg run-0001 --only race
    [ "$(gs race)" = pass ] || { echo "$d: $status $output $stderr"; false; }
  done
  touch_go
  cat > "$T/stubs/git" <<S
#!/bin/sh
case "\$*" in *[\ :]domain/thing) exit 128 ;; esac
exec "$T/bin/git" "\$@"
S
  chmod +x "$T/stubs/git"
  rg run-0002
  [ "$status" -eq 2 ]
  [[ "$stderr" == *"cannot look for ./domain/thing"* ]]
  [ ! -e "$T/trusted/reuse" ]
}

@test "reuse accepts ticked task boxes and no other plan change" {
  container_engine
  touch_go
  printf '%s\n' '---' 'slice: s' '---' '- [ ] before any task' '## Task 1: a' '- [ ] one' '- [n/a] two' '## Notes' '- [ ] three' > "$T/plan.md"
  seed
  cp "$T/plan.md" "$T/approved.md"
  sed -i 's/\[ \] one/[X] one/' "$T/plan.md"
  is hit "a ticked step"
  local e
  for e in 's/one/One/' 's/\[n\/a\]/[x]/' 's/\[ \] one/[n\/a] one/' 's/\[ \] three/[x] three/' 's/\[ \] before/[x] before/'; do
    sed "$e" "$T/approved.md" > "$T/plan.md"
    is miss "$e"
  done
  printf '%s' "$(cat "$T/approved.md")" > "$T/plan.md"
  is miss "no last newline"
}

# record: the one stored pass of HEAD.
record() { ls "$T/trusted/reuse/$(head_sha)"/*.json; }

@test "reuse misses on broken or nonpassing trusted records" {
  reuse_setup
  local rec keep="$T/keep.json" e k
  rec="$(record)"; cp -p "$rec" "$keep"
  [ "$(stat -c %a "$rec")" = 600 ]
  for k in version key match digest summary findings; do
    jq "del(.$k)" "$keep" > "$rec"
    is miss "no $k"
  done
  jq '.findings.findings += [{id: "T1", judgeable: true}]' "$keep" > "$rec"; is miss "changed since it was written"
  # Whole by its own digest, but not a full pass of exactly this check.
  while IFS= read -r e; do
    jq "$e" "$keep" > "$T/body"
    jq --arg d "$(jq -cS 'del(.digest)' "$T/body" | sha256sum | cut -d' ' -f1)" '.digest = $d' "$T/body" > "$rec"
    [ "$e" = . ] && k=hit || k=miss
    is "$k" "$e"
  done <<'ROWS'
.
.version = 0
.key = "x"
.match.limits.race_test = "1m"
.summary.verdict = "fail"
.summary.partial = true
ROWS
  : > "$rec"; is miss "empty"
  cat "$keep" "$keep" > "$rec"; is miss "two values"
  sed '1s/{/{"version": 1,/' "$keep" > "$rec"; is miss "a repeated key"
  { cat "$keep"; head -c 16777216 /dev/zero | tr '\0' ' '; } > "$rec"; is miss "too large"
  cp "$keep" "$rec"; chmod 0 "$rec"; is miss "unreadable"
  rm "$rec"; ln -s "$keep" "$rec"; is miss "a symlink"
  rm "$rec"; mkdir "$rec"; is miss "a directory"
  rmdir "$rec"; cp "$keep" "$rec"; is hit "the record restored"
}

@test "reuse takes a pass only from a gate that ran in the container" {
  reuse_setup
  local rec look; rec="$(record)"
  # Look-alikes where a doer can write, with the real store gone.
  mkdir -p "$WS/reuse"
  cp -R "$T/trusted/reuse/." "$WS/reuse/"
  look="$(jq -c . "$rec")"
  printf '#!/bin/sh\ncat "%s/look.json"\n' "$T" > "$T/runhook"; chmod +x "$T/runhook"
  printf '%s\n' "$look" > "$T/look.json"
  rm -rf "$T/trusted/reuse"
  GO_BUILD_RC=1 RIN=". + {reuse: $look, summary: $look.summary}" rg run-0002
  [ "$(gs build)" = fail ]
  [ ! -e "$T/trusted/reuse" ]
  rm "$T/runhook"
  is miss "after a failing run"

  # A host run neither stores a pass nor is given one.
  ARB_GATE_RUNNER=host rg run-0003
  [ "$(j .verdict)" = pass ]
  is miss "after a host run"
  seed
  : > "$T/stub.log"
  ARB_GATE_RUNNER=host rg run-0003
  grep -q '^go build' "$T/stub.log"
}

@test "fresh gates disable Go test result caching on every result run" {
  shard_fixture 12
  head_fail "$T/head.json"
  jq -c 'if .Action == "pass" and (.Test == "TestA" or .Test == null) then .Action = "fail" else . end' "$T/race.json" > "$T/r"; mv "$T/r" "$T/race.json"
  rerun_pass 1; rerun_pass 2
  record_go_args
  gates
  [ "$(j .verdict)" = pass ]
  local before; before="$(wc -l < "$T/goargs")"
  pass_all | jq -c 'select(.Test != "TestA")' > "$T/head.json"
  export ARB_TEST_SEM_LIMIT=2 REC='. + {test_defect: true, test_file: "domain/thing/thing_test.go"}'
  run_lib gates.sh "$(snap)" --init-key init --slice-key slice --repeat
  [ "$status" -eq 0 ]
  [ "$(j .passed)" = 20 ]
  [ "$(sed "1,${before}d" "$T/goargs" | grep -c -- '-count=1')" = 20 ]
  git -C "$WORK" push -q "$T/origin.git" HEAD:main
  run_lib gates.sh "$(BASE="$(head_sha)"; snap)" --init-key init --record-baseline
  [ "$status" -eq 0 ]
  [ "$(jq -r .command "$T/trusted/baselines/$(head_sha).json")" = "go test -json -timeout 30m -count=1 ./..." ]
  # Every kind of run took place, and each gave the flag exactly once.
  awk -F '\t' '$2 == "test" {
    c = 0; k = "suite"; race = ""
    for (i = 3; i <= NF; i++) { if ($i == "-count=1") c++; if ($i == "-race") race = "race "; if ($i == "-run" || $i == "-skip") k = "shard" }
    if (k == "shard" && $NF ~ /^example/) k = (race "rerun")
    if (k ~ /^race/) race = ""
    if (c != 1) print "no single -count=1: " $0
    print $1, race k }' "$T/goargs" | sort -u > "$T/kinds"
  run cat "$T/kinds"
  [ "$output" = "$(printf '%s\n' 'base race shard' 'base suite' 'head race rerun' 'head race shard' 'head rerun' 'head suite')" ]
}

@test "fresh gates use only this run validated baseline for exemptions" {
  local bl n row
  container_engine
  target_line adapter/x/fixture.txt "const u = \"https://h/#token=$(fx 0001)\""
  git -C "$WORK" merge -q --no-edit tgt
  bl="$T/trusted/baselines/$BASE.json"
  touch_go
  n="TestX/https://h/#token=$(fx 0001)/user"
  { name_events "$n"; ev domain/thing TestKnown fail; ev domain/thing - fail; } > "$T/head.json"
  cp "$T/head.json" "$T/base.json"
  seed
  is hit "the baseline the pass used"
  cp "$bl" "$T/bl.keep"

  # The pass leaned on the known failure and on the recorded name.
  while IFS= read -r row; do
    jq "$row" "$T/bl.keep" > "$bl"
    is miss "$row"
  done <<'ROWS'
del(.tests["example.com/m/domain/thing"].TestKnown)
.packages["example.com/m/domain/thing"] = "pass"
.race.tests["example.com/m/domain/thing"].TestRoot = "fail"
.race.covered = []
.sha = "0"
.os = "darwin"
ROWS
  sed '1s/{/{"version": 1,/' "$T/bl.keep" > "$bl"; is miss "a repeated key"
  rm "$bl"; is miss "no baseline"
  jq '.race.covered += ["./other"] | .race.packages["example.com/m/other"] = "pass" | .recorded_at = "later"' "$T/bl.keep" > "$bl"
  is hit "coverage of an unrelated package"

  # An invalid baseline excuses nothing, in the log scan either.
  jq '.os = "darwin"' "$T/bl.keep" > "$bl"
  rg run-0002
  [ "$(gs go-tests)" = fail ]
  [ "$(gs secrets)" = fail ]
  # A race name excuses only a package this change races.
  jq --arg n "$n" '.race.tests["example.com/m/other"] = {($n): "pass"}' "$T/bl.keep" > "$bl"
  { pass_all; ev domain/thing TestKnown fail; ev domain/thing - fail; name_events "$n" | sed 's#m/domain/thing#m/other#'; } > "$T/head.json"
  rg run-0002 --only go-tests,secrets
  [ "$(gs secrets)" = fail ]
}

@test "reuse needs a private copy of the tools, and a pass does not" {
  container_engine
  touch_go
  mkdir -m 500 "$T/trusted/pins"
  rg run-0001
  [ "$(j '.verdict + " " + (has("reused_from") | tostring)')" = "pass false" ]
  [[ "$stderr" == *"no reuse: no private copy of the tools"* ]]
  [ ! -e "$T/trusted/reuse" ]
}

@test "reuse works under any spelling of the trusted root" {
  reuse_setup
  local root
  for root in "$T//trusted" "$T/./trusted/"; do
    rsnap run-0002 > "$T/in"
    ARB_TRUSTED_ROOT="$root" run timeout 60 sh "$LIB/gates.sh" --init-key init --slice-key slice --shared-gate "$SHARED" < "$T/in"
    [ "$status" -eq 0 ]
    [[ "$output" == *'"reused_from": "run-0001"'* ]]
  done
}

@test "variables a caller leaves in the environment change no check" {
  touch_go
  local v
  for v in GIT_LITERAL_PATHSPECS=1 GIT_NOGLOB_PATHSPECS=1 "GIT_DIR=$T/none" "GIT_WORK_TREE=$T/none" "GIT_INDEX_FILE=$T/none/i" \
           "GIT_OBJECT_DIRECTORY=$T/none" GIT_NAMESPACE=x; do
    run --separate-stderr env "$v" sh "$LIB/gates.sh" --init-key init --slice-key slice --shared-gate "$SHARED" <<< "$(snap)"
    [ "$(j .verdict)" = pass ] || { echo "$v: $output $stderr"; false; }
  done
  container_engine
  RO_MOUNT="$T/stubs" rg run-0002
  [ "$(j .verdict)" = pass ]
  run grep -F "$T/stubs:" <<< "$(calls docker)"
  [ "$status" -eq 1 ]
}

@test "an approval that is not one strict JSON object approves nothing" {
  reuse_setup
  local in rec row
  in="$(rsnap run-0002)"
  rec="$T/trusted/evidence/run-0002/plan/$(jq -r .slice.plan_sha256 <<< "$in").json"
  cp "$rec" "$T/approval"
  for row in "two objects" "a repeated key"; do
    if [ "$row" = "two objects" ]; then cat "$T/approval" "$T/approval" > "$rec"
    else sed '1s/{/{"root_tests": [],/' "$T/approval" > "$rec"; fi
    run_lib gates.sh "$in" --init-key init --slice-key slice --shared-gate "$SHARED"
    [ "$(j .verdict)" = fail ]
    [[ "$(gd wiring)" == *"no approved plan"* ]] || { echo "$row"; false; }
  done
}

@test "a baseline that is not one well-formed value is refused" {
  touch_go
  gates
  local bl="$T/trusted/baselines/$BASE.json" row
  cp "$bl" "$T/bl.keep"
  while IFS= read -r row; do
    jq "$row" "$T/bl.keep" > "$bl"
    gates . --only go-tests
    [ "$(gs go-tests)" = fail ] || { echo "$row"; false; }
  done <<'ROWS'
(.tests["example.com/m/domain/thing"].TestA = "fail"), .
.packages["example.com/m/domain/thing"] = true
.tests["example.com/m/domain/thing"].TestA = "broken"
.tests["example.com/m/domain/thing"] = ["TestA"]
.race.covered = "./domain/thing"
.race.tests = []
ROWS
  sed '1s/{/{"tests": {},/' "$T/bl.keep" > "$bl"
  gates . --only go-tests
  [ "$(gs go-tests)" = fail ]
}

@test "a gate judges by the baseline it checked, whatever replaces it meanwhile" {
  touch_go
  { pass_all | jq -c 'select(.Test != null)'; ev domain/thing TestKnown fail; ev domain/thing - fail; } > "$T/race.json"
  cp "$T/race.json" "$T/race-base.json"
  local bl="$T/trusted/baselines/$BASE.json"
  # cp: is the recording lock held as a new baseline is captured?
  cat > "$T/stubs/cp" <<S
#!/bin/sh
case "\$1:\$2" in "$bl":*/baseline.view) (exec 3>>"$bl.record.lock"; if flock -n 3; then echo free; else echo held; fi) >> "$T/capture" ;; esac
exec "$T/bin/cp" "\$@"
S
  # comm: right after the coverage is compared, the baseline loses it.
  cat > "$T/stubs/comm" <<S
#!/bin/sh
"$T/bin/comm" "\$@" || exit 1
case "\$*" in *race.covered*) [ ! -e "$T/strip" ] || { jq '.race = {covered: [], packages: {}, tests: {}}' "$bl" > "$bl.x"; mv "$bl.x" "$bl"; } ;; esac
S
  chmod +x "$T/stubs/cp" "$T/stubs/comm"
  gates
  [ "$(gs race)" = pass ]
  [ "$(cat "$T/capture")" = held ]
  : > "$T/strip"
  gates
  [ "$(jq -c .race.covered "$bl")" = '[]' ]
  [ "$(gs race)" = pass ]
}

@test "a pass that cannot be stored still stands, and replaces nothing" {
  reuse_setup
  local rec dir; rec="$(record)"; dir="$(dirname "$rec")"
  echo other > "$rec"
  rg run-0002
  [ "$(j .verdict)" = pass ]
  [[ "$stderr" == *"not stored for reuse"* ]]
  [ "$(cat "$rec")" = other ]
  [ "$(ls -A "$dir")" = "$(basename "$rec")" ]
  rm "$rec"; chmod 500 "$dir"
  rg run-0003
  chmod 700 "$dir"
  [ "$(j .verdict)" = pass ]
  [[ "$stderr" == *"not stored for reuse"* ]]
}

@test "a full gate clears away the old tool copies of killed gates, and nothing else" {
  container_engine
  touch_go
  local p="$T/trusted/pins"
  mkdir -p "$p/pin.olddead1" "$p/pin.recent11" "$p/other" "$p/pin.
victim" "$WS/victim"
  : > "$p/pin.olddead1/gates.sh"
  touch -d '3 days ago' "$p/pin.olddead1" "$p/other" "$p/pin.
victim" "$WS/victim"
  cd "$WS"
  rg run-0001
  [ "$(j .verdict)" = pass ]
  [ ! -e "$p/pin.olddead1" ]
  [ -d "$p/pin.recent11" ]
  [ -d "$p/other" ]
  [ -d "$WS/victim" ]
}

@test "a full gate says why it did not reuse a pass" {
  container_engine
  touch_go
  why_not() { [[ "$stderr" == *"gates: no reuse: $1"* ]] || { echo "$1: $stderr"; false; }; }
  rg run-0001; why_not "no usable baseline yet"
  echo '{}' > "$(record)"
  rg run-0002; why_not "the stored pass is not as this script wrote it"
  rm "$(record)"
  rg run-0002; why_not "no stored pass matches"
  : > "$T/image.id"
  rg run-0002; why_not "the tools, image or plan cannot be pinned"
}

@test "a working file that cannot be written ends reuse, not the gate" {
  reuse_setup
  export TMPDIR="$T/tmpd"
  mkdir "$TMPDIR"
  # cp: as the shared gate is copied, which reuse does first, $BAD is in the way.
  cat > "$T/stubs/cp" <<S
#!/bin/sh
case "\$2" in */shared-gate.sh) for d in "$TMPDIR"/tmp.*; do [ ! -d "\$d/run" ] || mkdir "\$d/\$BAD"; done ;; esac
exec "$T/bin/cp" "\$@"
S
  chmod +x "$T/stubs/cp"
  export BAD
  for BAD in tools plan.norm named.raw reuse.named match.static.json digest.pkgs digest.json match.json pass.json seal; do
    is miss "$BAD"
  done
  BAD=none is hit "nothing in the way"
}

@test "named tests that cannot be read match no stored pass" {
  reuse_setup
  cat > "$T/stubs/jq" <<S
#!/bin/sh
case "\$*" in *"--arg k named_tests"*) exit 5 ;; esac
exec "$T/bin/jq" "\$@"
S
  chmod +x "$T/stubs/jq"
  RIN='.named_tests = "TestAbsent"' is miss "an unread list"
}

@test "tamper is clean only when both of its answers are false" {
  cp -R "$LIB" "$T/lib"
  LIB="$T/lib"
  printf '#!/bin/sh\ncat "%s/tamper.out"\n' "$T" > "$T/lib/tamper-gate.sh"
  touch_go
  local row
  echo '{"force_void": false, "needs_judge": false}' > "$T/tamper.out"
  gates . --only tamper
  [ "$(gs tamper)" = pass ]
  while IFS= read -r row; do
    printf '%s\n' "$row" > "$T/tamper.out"
    gates . --only tamper
    [ "$(gs tamper)" = fail ] || { echo "row: $row"; false; }
  done <<'ROWS'
{"force_void": null, "needs_judge": false}
{"force_void": false}
{"needs_judge": false}
{"force_void": false, "needs_judge": "true"}
{"force_void": false, "needs_judge": false} {"force_void": false, "needs_judge": false}

not json
ROWS
}

@test "a gate run from a library with a stray .pin makes no copy, reuses nothing and deletes nothing" {
  container_engine
  touch_go
  local src="$LIB"
  mkdir -p "$T/trusted/pins"
  for LIB in "$T/lib" "$T/pin.abcdefgh" "$T/trusted/pins/lib"; do
    cp -R "$src" "$LIB"
    : > "$LIB/.pin"
    seed
    [[ "$stderr" == *"no reuse: no private copy of the tools"* ]]
    [ -f "$LIB/gates.sh" ]
    [ ! -e "$T/trusted/reuse" ]
  done
}

@test "a tool copy that cannot tell it is one never copies again" {
  container_engine
  touch_go
  printf '#!/bin/sh\ncase "$*" in *-samefile*) exit 1 ;; esac\nexec "%s/bin/find" "$@"\n' "$T" > "$T/stubs/find"
  chmod +x "$T/stubs/find"
  rsnap run-0001 > "$T/in"
  run --separate-stderr timeout 120 sh "$LIB/gates.sh" --init-key init --slice-key slice --shared-gate "$SHARED" < "$T/in"
  [ "$(j .verdict)" = pass ]
  [ "$(ls "$T/trusted/pins" | wc -l)" -eq 1 ]
}

@test "a stray .pin never makes a judge recording delete the library" {
  cp -R "$LIB" "$T/lib"
  LIB="$T/lib"
  touch_go
  gates
  : > "$LIB/.pin"
  gates '.judge = {rulings: []}' --record-judge --judge-key judge $FAM
  [ "$status" -eq 0 ]
  [ -f "$LIB/gates.sh" ]
}

@test "a gate stopped while it stores a pass leaves no staging file" {
  container_engine
  touch_go
  cat > "$T/stubs/mv" <<S
#!/bin/sh
case "\$1" in -nT) echo "\$2" > "$T/staged"; kill -TERM "\$PPID"; exit 0 ;; esac
exec "$T/bin/mv" "\$@"
S
  chmod +x "$T/stubs/mv"
  rg run-0001
  [ "$status" -eq 1 ]
  [ -s "$T/staged" ]
  [ ! -e "$(cat "$T/staged")" ]
}

@test "a gate stopped while it waits for its stdin ends at once" {
  mkfifo "$T/stdin"
  exec 7<>"$T/stdin"
  mkdir "$T/tmpd"
  TMPDIR="$T/tmpd" sh "$LIB/gates.sh" --init-key init < "$T/stdin" > /dev/null 2>&1 3>&- 7>&- &
  local pid=$! i
  for i in $(seq 100); do ! ps -o comm= --ppid "$pid" | grep -qx cat || break; sleep 0.1; done
  kill -TERM "$pid"
  for i in $(seq 50); do ps -o stat= -p "$pid" | grep -qv Z || break; sleep 0.1; done
  run ps -o stat= -p "$pid"
  exec 7>&-
  [[ "$output" != [SRD]* ]]
}

@test "a cleanup that cannot repair every permission still removes the working files and the tool copy" {
  container_engine
  touch_go
  export TMPDIR="$T/tmpd"
  mkdir "$TMPDIR"
  printf '#!/bin/sh\n"%s/bin/chmod" "$@" || exit\n[ "$1" != -R ]\n' "$T" > "$T/stubs/chmod"
  "$T/bin/chmod" +x "$T/stubs/chmod"
  rg run-0001
  [ "$(j .verdict)" = pass ]
  [ -z "$(ls -A "$TMPDIR")" ]
  [ -z "$(ls -A "$T/trusted/pins")" ]
}

@test "a full gate refused for its arguments leaves no tool copy" {
  container_engine
  rg run-0001 --bogus
  [ "$status" -eq 2 ]
  [ -z "$(ls -A "$T/trusted/pins")" ]
}

@test "a missing python3 is not reported as an unapproved plan" {
  touch_go
  rm "$T/bin/python3"
  gates . --only tamper
  [ "$(gs tamper)" = fail ]
  [[ "$(gd tamper)" == *"python3 is missing"* ]]
}

# --- The part gate tests the packages a change reaches (decision 0166, item 2)

PART_ARGS="--init-key init --slice-key slice --only build,go-tests,race,dashboard,embedded-dist,scripts,format,layering,sqlc,secrets,tamper"

# gofile <path> <package> [<imported lib>...]: a Go file of the fixture module.
gofile() {
  local i
  mkdir -p "$WORK/$(dirname "$1")"
  { printf 'package %s\n\n' "$2"; for i in "${@:3}"; do printf 'import _ "example.com/m/lib/%s"\n' "$i"; done; } > "$WORK/$1"
}

# part_fixture: a base with the packages lib/{base <- leaf <- direct <- trans},
# lib/xtest (only its external test imports leaf, spelled so that the package
# graph alone can tell), lib/above (its test imports
# xtest, which no change of leaf reaches) and lib/alone, and its whole valid
# baseline. The go stub lists with the real go; its go test reports one
# passing test for each package it was given (TestAlone for lib/alone, else TestP). $BREAK "<base|head> <graph|list>
# <how>" spoils one listing; $FAILS fails that package's test (its re-run too
# with $STILL set); $MISSING loses that package's result; $EXTRA adds one.
part_fixture() {
  REALGO="$(PATH="$ORIG_PATH" command -v go)" || { echo "the real go is needed to list packages"; return 1; }
  export REALGO T
  SCOPE='["lib/", "docs/", "README.md", "samples/", "scripts/", "deploy/", "go.mod"]'
  gofile lib/base/base.go base
  gofile lib/leaf/leaf.go leaf base
  gofile lib/leaf/more.go leaf
  gofile lib/direct/direct.go direct leaf
  gofile lib/trans/trans.go trans direct
  gofile lib/xtest/xtest.go xtest
  { printf 'package xtest_test\n\nimport (\n\t"testing"\n\n\t_ "example.com/m/lib\\x2fleaf"\n)\n\nfunc TestP(t *testing.T) {}\n'; } > "$WORK/lib/xtest/x_test.go"
  gofile lib/above/above.go above
  gofile lib/above/above_test.go above xtest
  gofile lib/alone/alone.go alone
  change; set_base
  stub go '
export GOFLAGS=-mod=readonly GOPROXY=off GOTOOLCHAIN=local GOCACHE="$T/gocache" GOENV=off
case "$PWD" in *snap-base*) at=base ;; *) at=head ;; esac
case "$1" in
list)
  case "$2" in -deps) k=graph ;; *) k=list ;; esac
  case "${BREAK:-}" in "$at $k "*) how="${BREAK##* }" ;; *) how="" ;; esac
  o="$T/list.$$"
  "$REALGO" "$@" > "$o" || exit
  case "$how" in
    "") cat "$o" ;;
    fail) cat "$o"; exit 1 ;;
    once) cat "$o"; [ -e "$T/once" ] || { : > "$T/once"; exit 1; } ;;
    short) head -n 1 "$o" ;;
    torn) head -c 2000 "$o" ;;
    empty) ;;
    noimport) jq "if (.ImportPath | startswith(\"example.com/m/lib/xtest_test \")) then .Imports = [\"example.com/m/lib/lost\"] else . end" "$o" ;;
    nodep) jq "select(.ImportPath != \"example.com/m/lib/base\")" "$o" ;;
    nopkg) jq "select(.ImportPath | startswith(\"example.com/m/lib/trans\") | not)" "$o" ;;
    notest) jq "select(.ImportPath | endswith(\"lib/xtest.test\") | not)" "$o" ;;
    notdeps) jq "if (.ImportPath | endswith(\"lib/xtest.test\")) then .Imports = [] else . end" "$o" ;;
    error) jq "if .ImportPath == \"example.com/m/lib/trans\" then .Incomplete = true else . end" "$o" ;;
    moved) jq "if .ImportPath == \"example.com/m/lib/trans\" then .Dir += \"x\" else . end" "$o" ;;
    twice) cat "$o" "$o" ;;
    *) echo "unknown BREAK" >&2; exit 1 ;;
  esac
  rm -f "$o" ;;
test)
  pk=""; re=""; rc=0
  for a in "$@"; do case "$a" in ./...) pk="$("$REALGO" list ./...)" ;; example.com/*) pk="$pk $a" ;; -run) re=1 ;; esac; done
  for p in $pk ${EXTRA:+"$EXTRA"}; do
    [ "$p" != "${MISSING:-}" ] || continue
    r=pass; t=TestP; case "$p" in */lib/alone) t=TestAlone ;; esac
    if [ "$p" = "${FAILS:-}" ] && [ -z "$re" -o -n "${STILL:-}" ]; then r=fail; rc=1; fi
    printf "{\"Action\":\"run\",\"Package\":\"%s\",\"Test\":\"%s\"}\n{\"Action\":\"%s\",\"Package\":\"%s\",\"Test\":\"%s\"}\n{\"Action\":\"%s\",\"Package\":\"%s\"}\n" "$p" "$t" "$r" "$p" "$t" "$r" "$p"
  done
  exit "$rc" ;;
esac'
  whole_baseline
}

# whole_baseline: a valid baseline of the base, every package in it passing.
whole_baseline() {
  ALL="$(listed)"
  mkdir -p "$T/trusted/baselines"
  printf '%s\n' "$ALL" | jq -Rn --arg b "$BASE" '[inputs] as $p | {version: 1, sha: $b, os: "linux",
    packages: ($p | map({key: ., value: "pass"}) | from_entries), tests: ($p | map({key: ., value: {TestP: "pass"}}) | from_entries)}' \
    > "$T/trusted/baselines/$BASE.json"
}

# listed: the packages of the work tree.
listed() { (cd "$WORK" && GOFLAGS=-mod=readonly GOPROXY=off GOTOOLCHAIN=local "$REALGO" list ./... | sort); }

# part [<jq on stdin's JSON>]: the per-task gate, with an empty stub log.
part() {
  : > "$T/stub.log"
  # shellcheck disable=SC2086 # the arguments as ARB-slice gives them
  run_lib gates.sh "$(snap | jq -c "${1:-.}")" $PART_ARGS --shared-gate "$SHARED"
}

# from_base <shell>: a commit on the base, made by <shell> in the work tree.
from_base() { git -C "$WORK" checkout -q -f --detach "$BASE"; (cd "$WORK" && eval "$1"); change; }

# suite: the packages go test was given, in short; reran: of the re-runs.
suite() { calls go | grep '^test' | grep -v -- ' -run ' | sed 's/^test -json -timeout 30m -count=1 //; s|example.com/m/||g'; }

# whole <case> <why> [<packages>]: the part gate ran the whole suite, and says
# why and what.
whole() {
  local all="${3-$(listed)}"
  echo "$1: ran '$(suite)': $status $(gd go-tests) $stderr"
  [ "$(suite)" = ./... ]
  [[ "$(gd go-tests)" == *"selected the whole suite (./...), because $2"*": ${all//$'\n'/ }"?(";"*) ]]
}

@test "part gate runs changed packages and their reverse dependencies" {
  part_fixture
  printf '\nvar V = 2\n' >> "$WORK/lib/leaf/leaf.go"
  change
  : > "$T/stub.log"
  snap > "$T/in.json"
  # shellcheck disable=SC2086 # the arguments as ARB-slice gives them
  run --separate-stderr sh "$BATS_TEST_DIRNAME/../../scripts/arb/lib/gates.sh" $PART_ARGS --shared-gate "$SHARED" < "$T/in.json"
  [ "$status" -eq 0 ]
  [ "$(calls go | grep '^test')" = "test -json -timeout 30m -count=1 example.com/m/lib/direct example.com/m/lib/leaf example.com/m/lib/trans example.com/m/lib/xtest" ]
  [ "$(j .verdict)" = partial ]
  [ "$(gs go-tests)" = pass ]
  [ "$(j .gates.race.reason)" = part_gate ]
  [[ "$(gd go-tests)" == *"selected 4 of $(wc -l <<< "$ALL") packages, those the changed Go files reach: example.com/m/lib/direct example.com/m/lib/leaf example.com/m/lib/trans example.com/m/lib/xtest" ]]
  [ "$(jq -S . "$(evidence)/summary.json")" = "$(jq -S . <<< "$output")" ]
}

@test "part gate follows new, deleted and named packages" {
  part_fixture
  local row want how
  # Packages that import nothing, whose tests name lib/alone each in a way of
  # its own: a file of it, the package in a command, its directory, its path in
  # a program's text, the file above. And some naming a package at the top.
  while IFS='|' read -r row want; do
    gofile "lib/$row/a.go" "${row##*/}"
    printf "package ${row##*/}\n\n$want\n" > "$WORK/lib/$row/a_test.go"
  done <<'ROWS'
file|func src() string {\n\treturn "../alone/alone.go"\n}
cmd|const cmd = "go build " +\n\t"./lib/alone"
glob|const src = "../alone/*.go"
text|const src = `\nimport (\n\t"example.com/m/lib/alone"\n)\n`
alone/sub|const src = "../extra.go"
up|const dir = "../../top"
upfile|const src = "top/top.go"
uppath|const pkg = "example.com/m/top"
upglob|const src = "top/*.go"
helps|const pkg = "example.com/m/lib/_helper"
reach|const pkg = "example.com/m/lib/trans"
ROWS
  gofile top/top.go top
  # go lists lib/_helper as a dependency only, never in ./...
  gofile lib/_helper/h.go helper
  gofile lib/client/c.go client _helper
  # The external test of lib/cycle uses a package that imports lib/cycle, which
  # go builds again for it, with the internal test.
  gofile lib/cycle/c.go cycle
  gofile lib/cycle/c_test.go cycle
  gofile lib/user/u.go user cycle
  gofile lib/cycle/x_test.go cycle_test 'cycle"; import _ "example.com/m/lib\x2fuser'
  change; set_base; whole_baseline
  while IFS='|' read -r row want how; do
    from_base "$how"
    part
    echo "$row: $(gd go-tests) $stderr"
    [ "$(suite)" = "$want" ]
  done <<'ROWS'
a new package|lib/fresh|mkdir lib/fresh && echo 'package fresh' > lib/fresh/f.go
a deleted file|lib/direct lib/leaf lib/reach lib/trans lib/xtest|git rm -q lib/leaf/more.go
a dependency gone at the head only|lib/base lib/direct lib/leaf lib/reach lib/trans lib/xtest|echo 'package leaf' > lib/leaf/leaf.go && echo 'var V = 1' >> lib/base/base.go
a package tests name|lib/alone lib/alone/sub lib/cmd lib/file lib/glob lib/text|echo 'package alone' > lib/alone/extra.go
a package used by the test of one it imports|lib/cycle lib/user|echo 'var V = 1' >> lib/user/u.go
a package at the top|lib/up lib/upfile lib/upglob lib/uppath top|echo 'var V = 1' >> top/top.go
a package ./... leaves out|lib/client lib/helps|echo 'var V = 1' >> lib/_helper/h.go
such a package, deleted|lib/client lib/helps|git rm -q -r lib/_helper && echo 'package client' > lib/client/c.go
ROWS
}

@test "part gate judges the selected packages as the whole suite is judged" {
  part_fixture
  from_base "echo 'var V = 2' >> lib/leaf/leaf.go"
  # An importer without a result: incomplete, and nothing is run again.
  MISSING=example.com/m/lib/trans part
  [ "$(gs go-tests)" = fail ]
  [[ "$(gd go-tests)" == *"no result for expected package(s): example.com/m/lib/trans"*"selected 4 of"*"results came from: example.com/m/lib/direct example.com/m/lib/leaf example.com/m/lib/xtest" ]]
  [ -z "$(reruns)" ]
  # A new failure is run again alone.
  FAILS=example.com/m/lib/trans part
  [ "$(gs go-tests)" = pass ]
  [ "$(nflaky)" = 1 ]
  FAILS=example.com/m/lib/trans STILL=1 part
  [ "$(j .verdict)" = fail ]
  [[ "$(gd go-tests)" == *"2 new failure(s)"*"example.com/m/lib/trans TestP"* ]]
  [ "$(reruns | wc -l)" = 3 ]
  # A result of a package that was not selected.
  EXTRA=example.com/m/lib/alone part
  [ "$(gs go-tests)" = fail ]
  [[ "$(gd go-tests)" == *"a package that was not selected"* ]]
}

@test "part gate runs the whole suite for a path the package graph cannot place" {
  part_fixture
  local row why how
  mkdir -p "$WORK/lib/emb/sub" "$WORK/docs/a" "$WORK/docs/demo"
  printf 'package emb\n\nimport _ "embed"\n\n//go:embed sub/t.go\nvar S string\n' > "$WORK/lib/emb/e.go"
  echo 'package sub' > "$WORK/lib/emb/sub/t.go"
  echo data > "$WORK/lib/leaf/data.txt"
  printf 'package root\n\nimport _ "embed"\n\n//go:embed docs/a/*.md\nvar S embed.FS\n' > "$WORK/root.go"
  sed -i 's/import _/import/' "$WORK/root.go"
  echo one > "$WORK/docs/a/one.md"
  echo two > "$WORK/docs/a/two.md"
  echo 'module example.com/demo' > "$WORK/docs/demo/go.mod"
  echo 'package demo' > "$WORK/docs/demo/d.go"
  echo hello > "$WORK/README.md"
  change; set_base; whole_baseline
  # Every case also changes a Go file, which alone would be narrowed.
  while IFS='|' read -r row why how; do
    from_base "echo 'var V = 2' >> lib/leaf/leaf.go; $how"
    part
    whole "$row" "$why"
  done <<'ROWS'
go.mod|go.mod is not a Go file|echo '// more' >> go.mod
go.sum|go.sum is not a Go file|: > go.sum; echo >> go.sum
a Go file in testdata|lib/alone/testdata/x/x.go is in testdata|mkdir -p lib/alone/testdata/x; echo 'package x' > lib/alone/testdata/x/x.go
a file beside Go files|lib/leaf/data.txt is not a Go file|echo more >> lib/leaf/data.txt
such a file, deleted, its package too|lib/leaf/data.txt is not a Go file|git rm -q -r -f lib/leaf lib/xtest lib/direct lib/trans
scripts/|scripts/arb/lib/gates.sh is in scripts/|mkdir -p scripts/arb/lib; echo : > scripts/arb/lib/gates.sh
a Go file in samples/|samples/s/s.go is in scripts/, samples/|echo 'package s' > samples/s/s.go
deploy/|deploy/x is in scripts/, samples/ or deploy/|mkdir deploy; echo x > deploy/x
another file|dashboard/src/a.ts is not a Go file|echo >> dashboard/src/a.ts
a Go file go does not list|lib/_old/x.go is in no package of the head|mkdir lib/_old; echo 'package x' > lib/_old/x.go
a Go file under docs/ that go does not list|docs/_x/x.go is in no package of the head|mkdir -p docs/_x; echo 'package x' > docs/_x/x.go
an embedded Go file|lib/emb/sub/t.go is embedded|echo '// more' >> lib/emb/sub/t.go
an embedded document, added|docs/a/three.md is embedded|echo three > docs/a/three.md
an embedded document, deleted|docs/a/two.md is embedded|git rm -q docs/a/two.md
a top-level Markdown file|README.md is not a Go file|echo more >> README.md
a module under docs/ that joins this one|docs/demo/go.mod is not a Go file|git rm -q docs/demo/go.mod
a workspace file under docs/|docs/w/go.work is not a Go file|mkdir -p docs/w; echo 'go 1.25' > docs/w/go.work
a package path of odd characters|a package path is not a plain import path|mkdir lib/a+b; echo 'package ab' > lib/a+b/x.go
a symlink in the tree|a tree holds a symlink|ln -s alone.go lib/alone/link.go
a removed package|a package of the base is gone at the head: example.com/m/lib/alone|git rm -q -r lib/alone
ROWS
  from_base "echo 'var V = 2' >> lib/leaf/leaf.go"
  # Only a package outside the narrow set has the test; its failure counts.
  FAILS=example.com/m/lib/alone STILL=1 part '.named_tests = ["TestAlone"]'
  whole "a named test" "a named test is judged across every package"
  [ "$(gs go-tests)" = fail ]
  # Nothing changed at all.
  git -C "$WORK" checkout -q -f --detach "$BASE"
  part
  whole "no change" "no path changed"
}

@test "part gate runs the whole suite when a package listing cannot be trusted" {
  part_fixture
  from_base "echo 'var V = 2' >> lib/leaf/leaf.go"
  local why
  export BREAK
  while IFS='|' read -r BREAK why; do
    part
    whole "$BREAK" "$why"
    [ "$(gs go-tests)" = pass ]
  done <<'ROWS'
base graph fail|the packages of the base or the head cannot be listed
head graph fail|the packages of the base or the head cannot be listed
head list once|the packages of the base or the head cannot be listed
base list fail|the packages of the base or the head cannot be listed
head graph torn|the changed Go files cannot be mapped to packages
base graph empty|the package graph of the base is empty
head graph nodep|the package graph of the head lacks an import
head graph noimport|the package graph of the head lacks an import
head graph nopkg|the package graph and the package list of the head disagree
base list short|the package graph and the package list of the base disagree
head graph notest|the package graph of the head lacks the tests of a package
base graph notdeps|the package graph of the base lacks the tests of a package
head graph error|the package graph of the head has errors
head graph moved|a package of the head is not where its import path says
head graph twice|the package graph of the head is empty or names a package twice
ROWS
  # git fails at one of its steps.
  BREAK=""
  cat > "$T/stubs/git" <<S
#!/bin/sh
case " \$* " in *"\$CUT"*) exit 128 ;; esac
exec "$T/bin/git" "\$@"
S
  chmod +x "$T/stubs/git"
  export CUT
  while IFS='|' read -r CUT why; do
    part
    whole "git$CUT" "$why"
  done <<ROWS
 --diff-filter=a |the changed paths cannot be read
 ls-tree -r $BASE |the changed paths cannot be read
 ls-tree -r $(head_sha) |the changed paths cannot be read
 grep -l -w |the tests that name an affected package cannot be listed
ROWS
  rm "$T/stubs/git"
  # The whole suite's own list fails as well: it runs, and cannot pass.
  BREAK="head list fail" part
  whole "no list at all" "the packages of the base or the head cannot be listed" "its packages cannot be listed"
  [ "$(gs go-tests)" = fail ]
  [[ "$(gd go-tests)" == "go list ./...: exit 1"*"results came from: example.com/m/"* ]]
}

@test "part gate never tests fewer packages than it selected" {
  part_fixture
  from_base "echo 'var V = 2' >> lib/leaf/leaf.go"
  # $CUT: how jq loses packages, and says nothing of it.
  cat > "$T/stubs/jq" <<S
#!/bin/sh
case "\$CUT \$*" in
  "no line -r .pkgs[] "*) exit 0 ;;
  "one line -r .pkgs[] "*) "$T/bin/jq" "\$@" | head -n 1 ;;
  "no package --rawfile by "*) "$T/bin/jq" "\$@" | "$T/bin/jq" '.pkgs = []' ;;
  *) exec "$T/bin/jq" "\$@" ;;
esac
S
  chmod +x "$T/stubs/jq"
  export CUT
  for CUT in "no line" "one line" "no package"; do
    part
    whole "$CUT" "the selected packages cannot be read"
  done
  # The list shrinks after it was checked: the gate ends.
  rm "$T/stubs/jq"
  export TMPDIR="$T/tmpd"
  mkdir "$TMPDIR"
  cat > "$T/stubs/cp" <<S
#!/bin/sh
case "\$2" in */baseline.view) echo example.com/m/lib/leaf > "\${2%/*}/sel.pkgs" ;; esac
exec "$T/bin/cp" "\$@"
S
  chmod +x "$T/stubs/cp"
  part
  [ "$status" -eq 2 ]
  [[ "$stderr" == *"cannot read the packages to test"* ]]
}

@test "part gate runs no Go test for documents alone" {
  part_fixture
  rm "$T/trusted/baselines/$BASE.json"
  from_base "mkdir -p docs/samples/testdata; echo '- [x] step' > docs/samples/testdata/plan.json"
  part
  [ "$(j '.gates["go-tests"] | .status + " " + .reason')" = "skipped no_go_change" ]
  [[ "$(gd go-tests)" == "no Go package ran"* ]]
  [ -z "$(calls go | grep '^test')" ]
  [ ! -e "$T/trusted/baselines/$BASE.json" ]
  [ "$(j .verdict)" = partial ]
  # With a Go change beside them, they add nothing to its packages.
  from_base "mkdir docs; echo hi > docs/x.md; echo 'var V = 1' >> lib/alone/alone.go"
  part
  [ "$(suite)" = "$(printf '%s\n' ./... lib/alone)" ]
}

@test "only the per-task gate's exact arguments narrow the Go tests" {
  part_fixture
  from_base "echo 'var V = 2' >> lib/alone/alone.go"
  # They are the ones ARB-slice's manifest gives.
  # shellcheck disable=SC2086 # one line per argument
  [ "$(jq -c '.nodes[] | select(.id == "gates-part") | .config.args' "$BATS_TEST_DIRNAME/../../docs/state/orchestrator/arbitron-export/ARB-slice/workflow.json")" = \
    "$(printf '%s\n' $PART_ARGS | jq -Rnc '[inputs]')" ]
  local a
  while IFS= read -r a; do
    : > "$T/stub.log"
    # shellcheck disable=SC2086 # the arguments of each row
    run_lib gates.sh "$(snap | jq -c '.tier = "R2"')" --init-key init --shared-gate "$SHARED" $a
    [ "$(calls go | grep '^test' | grep -v -- -race)" = "test -json -timeout 30m -count=1 ./..." ] || { echo "$a: $(calls go)"; false; }
    [[ "$(gd go-tests)" != *selected* ]]
  done <<ROWS
--slice-key slice
--slice-key slice --only build,go-tests
--slice-key slice --only ${PART_ARGS##* },wiring
${PART_ARGS#*slice-key slice }
ROWS
}

# shell_fixture: three suites at the base; only a.bats names scripts/x.sh, which
# then changes.
shell_fixture() {
  mkdir -p "$WORK/tests/arb" "$WORK/scripts"
  echo 'run sh scripts/x.sh' > "$WORK/tests/arb/a.bats"
  echo 'run true' > "$WORK/tests/arb/b.bats"
  echo 'echo ok' > "$WORK/samples/s/c_test.sh"
  echo 'echo one' > "$WORK/scripts/x.sh"
  change; set_base
  echo 'echo two' > "$WORK/scripts/x.sh"
  change
  stub sh 'exec "'"$T"'/bin/sh" "$@"'
}

# suites_run: the shell suites that ran, bats and sh.
suites_run() {
  local r
  r="$(calls bats | grep -a '^tests/arb/'; calls sh | grep -a '^samples/.*_test\.sh$')"
  printf '%s' "${r//$'\n'/ }"
}

@test "part gate runs only the shell suites a change reaches" {
  shell_fixture
  : > "$T/stub.log"
  snap > "$T/in.json"
  # shellcheck disable=SC2086 # the arguments as ARB-slice gives them
  run --separate-stderr sh "$BATS_TEST_DIRNAME/../../scripts/arb/lib/gates.sh" $PART_ARGS --shared-gate "$SHARED" < "$T/in.json"
  echo "$(suites_run): $(gd scripts) $stderr"
  [ "$(suites_run)" = tests/arb/a.bats ]
  [ "$(gs scripts)" = pass ]
  [[ "$(gd scripts)" == *"bats 1 suite(s), 0 sh test(s); selected 1 of 3 suites, the suites that reach the changed files: tests/arb/a.bats" ]]
  [ "$(j .verdict)" = partial ]
  # Any other call runs every suite, and says nothing of a selection.
  : > "$T/stub.log"
  gates
  [ "$(suites_run)" = "tests/arb/a.bats tests/arb/b.bats samples/s/c_test.sh" ]
  [[ "$(gd scripts)" != *selected* ]]
  # A selected suite that fails is a failure, and the detail says what ran.
  BATS_RC=1 part
  [ "$(gs scripts)" = fail ]
  [[ "$(gd scripts)" == *"bats tests/arb/a.bats"*"selected 1 of 3 suites"* ]]
  # A script that is gone may be used by any of them.
  git -C "$WORK" rm -q scripts/x.sh; change
  part
  [ "$(suites_run)" = "tests/arb/a.bats tests/arb/b.bats samples/s/c_test.sh" ]
  [[ "$(gd scripts)" == *"selected every suite (3), because scripts/x.sh is gone at the head" ]]
  # A change that only an sh suite reaches: no bats suite runs.
  set_base
  echo 'echo more' >> "$WORK/samples/s/c_test.sh"; change
  part
  [ "$(suites_run)" = samples/s/c_test.sh ]
  [[ "$(gd scripts)" == *"bats 0 suite(s), 1 sh test(s); selected 1 of 3 suites"* ]]
}

@test "part gate runs every shell suite when the selector fails" {
  shell_fixture
  cp -R "$LIB" "$T/lib"
  LIB="$T/lib"
  local row body
  while IFS='|' read -r row body; do
    printf '%s\n' "$body" > "$LIB/shell-suites.sh"
    part
    echo "$row: $(suites_run): $(gd scripts) $stderr"
    [ "$(suites_run)" = "tests/arb/a.bats tests/arb/b.bats samples/s/c_test.sh" ]
    [ "$(gs scripts)" = pass ]
    [[ "$(gd scripts)" == *"selected every suite, because the selector gave no usable answer" ]]
  done <<'ROWS'
exit 1|exit 1
an answer, then exit 1|echo '{"mode":"some","reason":"r","suites":["tests/arb/a.bats"]}'; exit 1
no answer|:
not JSON|echo some
two modes|echo '{"mode":"all","mode":"some","reason":"r","suites":["tests/arb/a.bats"]}'
suites by name|echo '{"mode":"some","reason":"r","suites":{"x":"tests/arb/a.bats"}}'
a name of two lines|printf %s '{"mode":"some","reason":"r","suites":["tests/arb/a.bats\nx"]}'
a list that cannot be written|mkdir "${2%/*}/bats.sel"; echo '{"mode":"some","reason":"r","suites":["tests/arb/a.bats"]}'
two answers|for i in 1 2; do echo '{"mode":"some","reason":"r","suites":["tests/arb/a.bats"]}'; done
no suite|echo '{"mode":"some","reason":"r","suites":[]}'
a suite that is not one|echo '{"mode":"some","reason":"r","suites":["tests/arb/a.bats","tests/arb/z.bats"]}'
a suite twice|echo '{"mode":"some","reason":"r","suites":["tests/arb/a.bats","tests/arb/a.bats"]}'
all, but not all|echo '{"mode":"all","reason":"r","suites":["tests/arb/a.bats"]}'
half a character|printf %s '{"mode":"some","reason":"r","suites":["tests/arb/a.bats","tests/arb/\udcff.bats"]}'
another mode|echo '{"mode":"few","reason":"r","suites":["tests/arb/a.bats"]}'
no reason|echo '{"mode":"some","suites":["tests/arb/a.bats"]}'
ROWS
  # A good answer, but the lists made of it cannot be counted, or lose a line.
  echo "echo '{\"mode\":\"some\",\"reason\":\"r\",\"suites\":[\"tests/arb/a.bats\"]}'" > "$LIB/shell-suites.sh"
  part
  [ "$(suites_run)" = tests/arb/a.bats ]
  local wc
  for wc in 'exit 1' 'echo 0; exit' 'echo 08; exit'; do
    stub wc 'case "$(readlink /proc/self/fd/0)" in *.sel|*.got) '"$wc"' ;; esac; exec "'"$T"'/bin/wc" "$@"'
    part
    echo "wc: $wc: $status $(suites_run): $(gd scripts) $stderr"
    [ "$(suites_run)" = "tests/arb/a.bats tests/arb/b.bats samples/s/c_test.sh" ]
  done
  rm "$T/stubs/wc"
  # Or the names cannot be checked.
  stub grep 'case "$1" in -qvxE) exit 2 ;; esac; exec "'"$T"'/bin/grep" "$@"'
  part
  [ "$(suites_run)" = "tests/arb/a.bats tests/arb/b.bats samples/s/c_test.sh" ]
  rm "$T/stubs/grep" "$LIB/shell-suites.sh"
  part
  [ "$(suites_run)" = "tests/arb/a.bats tests/arb/b.bats samples/s/c_test.sh" ]
  # A suite whose name is not plain: jq reads the first two and the answer's
  # \udcff all as one name, and the third is refused by the same rule.
  local name
  for name in $'\xef\xbf\xbd|\\udcff' $'\xff|\\udcff' 'a b|a b'; do
    printf '%s\n' "printf %s '{\"mode\":\"some\",\"reason\":\"r\",\"suites\":[\"tests/arb/${name#*|}.bats\"]}'" > "$LIB/shell-suites.sh"
    echo 'run true' > "$WORK/tests/arb/${name%|*}.bats"; change
    LC_ALL=C part
    echo "$name: $(suites_run): $(gd scripts) $stderr"
    [ "$(calls bats | grep -ac '^tests/arb/')" -eq 3 ]
    [[ "$(suites_run)" == *"tests/arb/${name%|*}.bats"* ]]
    [[ "$(gd scripts)" == *"selected every suite, because the name of one is not plain" ]]
    rm "$WORK/tests/arb/${name%|*}.bats"
  done
}

@test "part gate uses the selector it started with" {
  shell_fixture
  cp -R "$LIB" "$T/lib"
  LIB="$T/lib"
  # Installed while the gate runs: one that leaves the failing suite out.
  echo "echo '{\"mode\":\"some\",\"reason\":\"r\",\"suites\":[\"tests/arb/b.bats\"]}'" > "$T/new.sh"
  GO_BUILD_HOOK="cp '$T/new.sh' '$LIB/shell-suites.sh'" part
  cmp "$T/new.sh" "$LIB/shell-suites.sh"
  [ "$(suites_run)" = tests/arb/a.bats ]
  # Installed while the gate copies it: what it has is not the selector.
  stub cp '"'"$T"'/bin/cp" "$@" || exit 1
case "$2" in */tmp.*/shell-suites.sh) "'"$T"'/bin/cp" "'"$T"'/new.sh" "$2" ;; esac'
  cp "$BATS_TEST_DIRNAME/../../scripts/arb/lib/shell-suites.sh" "$LIB/shell-suites.sh"
  part
  [ "$(suites_run)" = "tests/arb/a.bats tests/arb/b.bats samples/s/c_test.sh" ]
}

@test "part gate reports a selection of any length" {
  shell_fixture
  cp -R "$LIB" "$T/lib"
  LIB="$T/lib"
  # Longer than one argument of a command may be (128 KiB).
  cat > "$LIB/shell-suites.sh" <<'S'
printf '{"mode":"some","reason":"%s","suites":["tests/arb/a.bats"]}' "$(head -c 140000 /dev/zero | tr '\0' r)"
S
  part
  [ "$status" -eq 0 ]
  [ "$(suites_run)" = tests/arb/a.bats ]
  [[ "$(gd scripts)" == *"rrr: tests/arb/a.bats" ]]
}
