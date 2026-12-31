#!/usr/bin/env bats
# Tests for scripts/ops/go-test-rerun.sh: run `go test -json` and, when tests
# fail, re-run each failing top-level test alone, up to three times; a test
# fails the run only if it fails every time (decision 0128, after 0063).
# Anything that is not a plain test failure fails at once, with no re-runs:
# a build error, a panic, a data race, a test that never finished (a package
# timeout, a killed test binary), a package that fails outside any test, more
# than ten failing tests. A re-run counts as a pass only if go reports the
# test, and every subtest that had failed, as passed.
#
# These run the real go against a throwaway module. A test's behaviour on each
# run comes from a counter: bump returns 1 on the first run, 2 on the second...

setup() {
  SCRIPT="$BATS_TEST_DIRNAME/../../scripts/ops/go-test-rerun.sh"
  M="$BATS_TEST_TMPDIR/mod"
  export GTR_STATE="$BATS_TEST_TMPDIR/state" GOWORK=off GOTOOLCHAIN=local GOFLAGS=
  mkdir -p "$M" "$GTR_STATE"
  printf 'module ex.com/m\n\ngo 1.25\n' > "$M/go.mod"
  cd "$M"
}

# pkg <name> <test functions...>: a package whose tests can call bump.
pkg() {
  local d="$M/$1"; shift
  mkdir -p "$d"
  cat > "$d/helper_test.go" <<EOF
package ${d##*/}

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func bump(t *testing.T, name string) int {
	f := filepath.Join(os.Getenv("GTR_STATE"), "${d##*/}."+name)
	b, _ := os.ReadFile(f)
	n, _ := strconv.Atoi(string(b))
	n++
	os.WriteFile(f, []byte(strconv.Itoa(n)), 0o600)
	return n
}

var _ = testing.Short
EOF
  printf 'package %s\n\nimport (\n\t"os"\n\t"syscall"\n\t"testing"\n\t"time"\n)\n\nvar _, _, _ = time.Second, os.Exit, syscall.Getpid\n\n%s\n' \
    "${d##*/}" "$(printf '%s\n' "$@")" > "$d/x_test.go"
}
runs() { cat "$GTR_STATE/$1" 2>/dev/null || echo 0; }

@test "a passing run exits 0 and re-runs nothing" {
  pkg a 'func TestA(t *testing.T) { bump(t, "A") }'
  run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 0 ]
  [ "$(runs a.A)" -eq 1 ]
  [[ "$output" != *"go-test-rerun:"* ]]
}

@test "a test that fails once and then passes alone is flaky: exit 0" {
  pkg a 'func TestFlaky(t *testing.T) { if bump(t, "F") == 1 { t.Fatal("first run fails") } }' \
        'func TestOK(t *testing.T) { bump(t, "OK") }'
  run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 0 ]
  [[ "$output" == *"go-test-rerun: re-run 1 of ex.com/m/a TestFlaky"* ]]
  [[ "$output" == *"go-test-rerun: flaky: ex.com/m/a TestFlaky"* ]]
  [ "$(runs a.F)" -eq 2 ]
  [ "$(runs a.OK)" -eq 1 ]
}

@test "a test that fails every one of its three re-runs fails the run" {
  pkg a 'func TestBroken(t *testing.T) { bump(t, "B"); t.Fatal("always") }'
  run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 1 ]
  [[ "$output" == *"go-test-rerun: failed every time: ex.com/m/a TestBroken"* ]]
  [ "$(runs a.B)" -eq 4 ]
}

@test "re-runs stop at the first pass" {
  pkg a 'func TestT(t *testing.T) { if bump(t, "T") < 3 { t.Fatal("twice") } }'
  run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 0 ]
  [ "$(runs a.T)" -eq 3 ]
}

@test "each failed re-run's output is printed with its attempt number" {
  pkg a 'func TestT(t *testing.T) { if n := bump(t, "T"); n < 3 { t.Fatalf("attempt-marker-%d", n) } }'
  run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 0 ]
  [[ "$output" == *"re-run 1 of ex.com/m/a TestT failed"* ]]
  [[ "$output" == *"attempt-marker-2"* ]]
}

@test "a failing subtest re-runs its top-level test, and its subtests must pass" {
  pkg a 'func TestP(t *testing.T) { n := bump(t, "P"); t.Run("one", func(t *testing.T) { if n == 1 { t.Fatal("x") } }); t.Run("two", func(t *testing.T) {}) }'
  run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 0 ]
  [ "$(runs a.P)" -eq 2 ]
}

@test "a failed subtest that does not run again is not a pass" {
  pkg a 'func TestP(t *testing.T) { if bump(t, "P") == 1 { t.Run("gone", func(t *testing.T) { t.Fatal("x") }) } }'
  run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 1 ]
}

@test "a re-run that skips the test is not a pass" {
  pkg a 'func TestS(t *testing.T) { if bump(t, "S") == 1 { t.Fatal("x") }; t.Skip("skipped") }'
  run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 1 ]
}

@test "one real failure among flaky ones fails the run" {
  pkg a 'func TestFlaky(t *testing.T) { if bump(t, "F") == 1 { t.Fatal("x") } }'
  pkg b 'func TestBroken(t *testing.T) { t.Fatal("always") }'
  run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 1 ]
  [[ "$output" == *"flaky: ex.com/m/a TestFlaky"* ]]
  [[ "$output" == *"failed every time: ex.com/m/b TestBroken"* ]]
}

@test "a build error fails at once, with its diagnostics printed and no re-runs" {
  pkg a 'func TestFlaky(t *testing.T) { if bump(t, "F") == 1 { t.Fatal("x") } }'
  pkg b 'func TestB(t *testing.T) { undefinedThing() }'
  run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 1 ]
  [[ "$output" == *"undefined: undefinedThing"* ]]
  [[ "$output" == *"go-test-rerun: ex.com/m/b"* ]]
  [ "$(runs a.F)" -eq 1 ]
}

@test "a package timeout after an earlier failure fails at once" {
  pkg a 'func TestA(t *testing.T) { if bump(t, "A") == 1 { t.Fatal("x") } }' \
        'func TestHang(t *testing.T) { time.Sleep(30 * time.Second) }'
  run "$SCRIPT" -count=1 -timeout 3s ./...
  [ "$status" -eq 1 ]
  [ "$(runs a.A)" -eq 1 ]
}

@test "a panic inside a test fails at once, even if the test would pass alone" {
  pkg a 'func TestP(t *testing.T) { if bump(t, "P") == 1 { panic("boom") } }' \
        'func TestLater(t *testing.T) { bump(t, "L") }'
  run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 1 ]
  [ "$(runs a.P)" -eq 1 ]
}

@test "a package that fails outside any test fails at once" {
  pkg a 'func TestFlaky(t *testing.T) { if bump(t, "F") == 1 { t.Fatal("x") } }'
  pkg b 'func TestMain(m *testing.M) { if m.Run() == 0 { os.Exit(3) } }' 'func TestB(t *testing.T) {}'
  run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 1 ]
  [ "$(runs a.F)" -eq 1 ]
}

@test "a test binary killed mid-test fails at once" {
  pkg a 'func TestA(t *testing.T) { if bump(t, "A") == 1 { t.Fatal("x") } }' \
        'func TestK(t *testing.T) { if bump(t, "K") == 1 { syscall.Kill(os.Getpid(), syscall.SIGKILL) } }'
  run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 1 ]
  [ "$(runs a.A)" -eq 1 ]
}

@test "go test failing with no test or package result fails the run" {
  mkdir -p "$BATS_TEST_TMPDIR/bin"
  printf '#!/bin/bash\n[ "$1" = env ] && exit 0\necho "go: setup broke" >&2\nexit 1\n' > "$BATS_TEST_TMPDIR/bin/go"
  chmod +x "$BATS_TEST_TMPDIR/bin/go"
  pkg a 'func TestA(t *testing.T) { bump(t, "A") }'
  PATH="$BATS_TEST_TMPDIR/bin:$PATH" run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 1 ]
  [[ "$output" == *"no failing test"* ]]
}

@test "a failing test whose name is not plain ASCII fails, never re-run" {
  pkg a 'func TestÉcole(t *testing.T) { if bump(t, "E") == 1 { t.Fatal("x") } }'
  run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 1 ]
  [[ "$output" == *"not a plain ASCII Go identifier"* ]]
  [ "$(runs a.E)" -eq 1 ]
}

@test "a re-run keeps -timeout and -race, adds -count=1 and names the package" {
  local real; real="$(command -v go)"
  mkdir -p "$BATS_TEST_TMPDIR/bin"
  printf '#!/bin/bash\n[ "$1" = env ] || printf "%%s\\n" "$*" >> "$GTR_STATE/argv"\nexec %q "$@"\n' "$real" > "$BATS_TEST_TMPDIR/bin/go"
  chmod +x "$BATS_TEST_TMPDIR/bin/go"
  pkg a 'func TestFlaky(t *testing.T) { if bump(t, "F") == 1 { t.Fatal("x") } }'
  PATH="$BATS_TEST_TMPDIR/bin:$PATH" run "$SCRIPT" -timeout 2m -race -count=1 ./a/
  [ "$status" -eq 0 ]
  [ "$(sed -n 1p "$GTR_STATE/argv")" = "test -json -timeout 2m -race -count=1 ./a/" ]
  [ "$(sed -n 2p "$GTR_STATE/argv")" = "test -json -timeout 2m -race -count=1 -run ^TestFlaky\$ ex.com/m/a" ]
}

@test "a re-run that hits a panic stops the run at once" {
  pkg a 'func TestT(t *testing.T) { n := bump(t, "T"); if n == 1 { t.Fatal("x") }; if n == 2 { panic("boom") } }'
  run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 1 ]
  [ "$(runs a.T)" -eq 2 ]
}

@test "more than ten failing tests fail at once, with no re-runs" {
  local fns="" i
  for i in 1 2 3 4 5 6 7 8 9 10 11; do fns="$fns func Test$i(t *testing.T) { bump(t, \"$i\"); t.Fatal(\"x\") }"$'\n'; done
  pkg a "$fns"
  run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 1 ]
  [[ "$output" == *"11 failing tests"* ]]
  [ "$(runs a.1)" -eq 1 ]
}

@test "the test output streams as go prints it, not as JSON" {
  pkg a 'func TestFlaky(t *testing.T) { if bump(t, "F") == 1 { t.Fatal("visible-marker") } }'
  run "$SCRIPT" -count=1 ./...
  [[ "$output" == *"--- FAIL: TestFlaky"* ]]
  [[ "$output" == *"visible-marker"* ]]
  [[ "$output" != *'"Action"'* ]]
}

@test "a data race fails at once, even if the test would pass alone" {
  pkg a 'func TestR(t *testing.T) { if bump(t, "R") == 1 { x := 0; done := make(chan bool); go func() { x++; done <- true }(); x++; <-done } }'
  run "$SCRIPT" -count=1 -race ./...
  [ "$status" -eq 1 ]
  [[ "$output" == *"DATA RACE"* ]]
  [ "$(runs a.R)" -eq 1 ]
}

@test "flags outside the allowlist are refused before go runs" {
  pkg a 'func TestA(t *testing.T) { bump(t, "A") }'
  for args in "-run TestA ./..." "--run=^$ ./..." "-test.run=^$ ./..." "-skip TestA ./..." \
              "-failfast ./..." "-shuffle on ./..." "-count=2 ./..." "-count 1 ./..." \
              "-coverprofile c ./..." "ex.com/m/a" "-timeout" ""; do
    # shellcheck disable=SC2086
    run "$SCRIPT" $args
    [ "$status" -eq 2 ] || { echo "accepted: $args"; return 1; }
  done
  [ "$(runs a.A)" -eq 0 ]
}

@test "the allowed flags reach go" {
  pkg a 'func TestA(t *testing.T) { bump(t, "A") }'
  run "$SCRIPT" -v -count=1 -timeout=1m -timeout 2m ./a/
  [ "$status" -eq 0 ]
  [ "$(runs a.A)" -eq 1 ]
  [[ "$output" == *"=== RUN   TestA"* ]]
}

@test "a re-run with a passing and a failing test of the same name is not a pass" {
  pkg a 'func TestDup(t *testing.T) { bump(t, "in") }'
  printf 'package a_test\n\nimport "testing"\n\nfunc TestDup(t *testing.T) { t.Fatal("external always fails") }\n' > "$M/a/ext_test.go"
  run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 1 ]
  [[ "$output" == *"ran more than once"* ]]
}

@test "a package killed after its tests finish fails at once" {
  pkg a 'func TestFlaky(t *testing.T) { if bump(t, "F") == 1 { t.Fatal("x") } }' \
        'func TestMain(m *testing.M) { c := m.Run(); if c != 0 { syscall.Kill(os.Getpid(), syscall.SIGKILL) }; os.Exit(c) }'
  run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 1 ]
  [ "$(runs a.F)" -eq 1 ]
}

@test "a subtest that first fails in a re-run must pass in a later one" {
  pkg a 'func TestP(t *testing.T) { n := bump(t, "P"); t.Run("A", func(t *testing.T) { if n == 1 { t.Fatal("x") } }); if n == 2 { t.Run("B", func(t *testing.T) { t.Fatal("y") }) } }'
  run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 1 ]
  [[ "$output" == *"failed every time: ex.com/m/a TestP"* ]]
}

@test "test-selection flags in the GOFLAGS environment are refused" {
  pkg a 'func TestA(t *testing.T) { bump(t, "A") }'
  for g in '-run=^$' '-skip=TestA' '-test.run=x' '--failfast' '-count=3' '-shuffle=on'; do
    GOFLAGS="$g" run "$SCRIPT" -count=1 ./...
    [ "$status" -eq 2 ] || { echo "accepted GOFLAGS=$g"; return 1; }
  done
  [ "$(runs a.A)" -eq 0 ]
  GOFLAGS=-mod=mod run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 0 ]
}

@test "a run that exits 0 with a failed test still fails" {
  pkg a 'func TestB(t *testing.T) { t.Fatal("always") }' 'func TestMain(m *testing.M) { m.Run(); os.Exit(0) }'
  run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 1 ]
}

@test "a re-run that exits non-zero with no events stops the run at once" {
  local real; real="$(command -v go)"
  mkdir -p "$BATS_TEST_TMPDIR/bin"
  printf '#!/bin/bash\n[ "$1" = env ] && exec %q "$@"\nn=$(( $(cat "$GTR_STATE/calls" 2>/dev/null || echo 0) + 1 )); echo $n > "$GTR_STATE/calls"\n[ $n -eq 2 ] && exit 1\nexec %q "$@"\n' "$real" "$real" > "$BATS_TEST_TMPDIR/bin/go"
  chmod +x "$BATS_TEST_TMPDIR/bin/go"
  pkg a 'func TestFlaky(t *testing.T) { if bump(t, "F") == 1 { t.Fatal("x") } }'
  PATH="$BATS_TEST_TMPDIR/bin:$PATH" run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 1 ]
  [ "$(cat "$GTR_STATE/calls")" -eq 2 ]
}

@test "a test that exits mid-run without a panic or signal fails at once" {
  pkg a 'func TestA(t *testing.T) { if bump(t, "A") == 1 { t.Fatal("x") } }' \
        'func TestE(t *testing.T) { if bump(t, "E") == 1 { os.Exit(1) } }'
  run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 1 ]
  [[ "$output" == *"never finished"* ]]
  [ "$(runs a.A)" -eq 1 ]
}

@test "a failing test whose name ran twice in one package is ambiguous: never re-run" {
  pkg a 'func TestDup(t *testing.T) { bump(t, "in") }'
  cat > "$M/a/ext_test.go" <<'GO'
package a_test

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDup(t *testing.T) {
	f := filepath.Join(os.Getenv("GTR_STATE"), "ext")
	if _, err := os.Stat(f); err != nil {
		os.WriteFile(f, nil, 0o600)
		t.Fatal("first run fails")
	}
	t.Skip("then skips")
}
GO
  run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 1 ]
  [[ "$output" == *"ran more than once"* ]]
  [ "$(runs a.in)" -eq 1 ]
}

@test "GOFLAGS outside its allowlist is refused, quoted or set with go env -w" {
  pkg a 'func TestA(t *testing.T) { bump(t, "A") }'
  for g in '"-run=^$"' '-short' '-c' '-n' "'-skip=TestA'"; do
    GOFLAGS="$g" run "$SCRIPT" -count=1 ./...
    [ "$status" -eq 2 ] || { echo "accepted GOFLAGS=$g"; return 1; }
  done
  export GOENV="$BATS_TEST_TMPDIR/goenv"
  GOFLAGS= go env -w GOFLAGS=-run=x
  run env -u GOFLAGS "$SCRIPT" -count=1 ./...
  [ "$status" -eq 2 ]
  [ "$(runs a.A)" -eq 0 ]
  GOFLAGS= go env -w GOFLAGS='-mod=mod -trimpath'
  run env -u GOFLAGS "$SCRIPT" -count=1 ./...
  [ "$status" -eq 0 ]
}

@test "a crash dump after the tests fails at once, even with a flaky failure in the package" {
  pkg a 'func TestFlaky(t *testing.T) { if bump(t, "F") == 1 { t.Fatal("x") } }' \
        'func TestMain(m *testing.M) { c := m.Run(); if c != 0 { syscall.Kill(os.Getpid(), syscall.SIGQUIT); select {} }; os.Exit(c) }'
  run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 1 ]
  [ "$(runs a.F)" -eq 1 ]
}

@test "a kill after unterminated output fails at once" {
  pkg a 'func TestFlaky(t *testing.T) { if bump(t, "F") == 1 { t.Fatal("x") } }' \
        'func TestMain(m *testing.M) { c := m.Run(); if c != 0 { os.Stdout.WriteString("cleanup..."); syscall.Kill(os.Getpid(), syscall.SIGKILL) }; os.Exit(c) }'
  run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 1 ]
  [ "$(runs a.F)" -eq 1 ]
}

# fakego <body>: a go wrapper; $real is the real go, $n the call number.
fakego() {
  mkdir -p "$BATS_TEST_TMPDIR/bin"
  { printf '#!/bin/bash\nreal=%q\n[ "$1" = env ] && exec "$real" "$@"\nn=$(( $(cat "$GTR_STATE/calls" 2>/dev/null || echo 0) + 1 )); echo $n > "$GTR_STATE/calls"\n' "$(command -v go)"; echo "$1"; } > "$BATS_TEST_TMPDIR/bin/go"
  chmod +x "$BATS_TEST_TMPDIR/bin/go"
}

@test "a go test cut off before its packages finish fails at once" {
  fakego 'if [ $n -eq 1 ]; then "$real" "$@" | sed "/\"Action\":\"fail\",\"Package\":\"ex.com\/m\/a\",\"Test\":\"TestFlaky\"/q"; exit 1; fi; exec "$real" "$@"'
  pkg a 'func TestFlaky(t *testing.T) { if bump(t, "F") == 1 { t.Fatal("x") } }' 'func TestLater(t *testing.T) {}'
  PATH="$BATS_TEST_TMPDIR/bin:$PATH" run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 1 ]
  [ "$(cat "$GTR_STATE/calls")" -eq 1 ]
}

@test "a go test killed by a signal fails at once" {
  fakego 'if [ $n -eq 1 ]; then "$real" "$@"; exit 137; fi; exec "$real" "$@"'
  pkg a 'func TestFlaky(t *testing.T) { if bump(t, "F") == 1 { t.Fatal("x") } }'
  PATH="$BATS_TEST_TMPDIR/bin:$PATH" run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 1 ]
  [ "$(cat "$GTR_STATE/calls")" -eq 1 ]
}

@test "a jq failure while capturing events fails closed with exit 3" {
  mkdir -p "$BATS_TEST_TMPDIR/jqbin"
  printf '#!/bin/bash\nexit 5\n' > "$BATS_TEST_TMPDIR/jqbin/jq"
  chmod +x "$BATS_TEST_TMPDIR/jqbin/jq"
  pkg a 'func TestA(t *testing.T) {}'
  PATH="$BATS_TEST_TMPDIR/jqbin:$PATH" run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 3 ]
  [[ "$output" == *"capturing go test's events failed"* ]]
}

@test "a jq failure while reading a passing run's events fails closed with exit 3" {
  mkdir -p "$BATS_TEST_TMPDIR/jqbin"
  printf '#!/bin/bash\ncase " $* " in *" -se "*) exit 5 ;; esac\nexec %q "$@"\n' "$(command -v jq)" > "$BATS_TEST_TMPDIR/jqbin/jq"
  chmod +x "$BATS_TEST_TMPDIR/jqbin/jq"
  pkg a 'func TestA(t *testing.T) {}'
  PATH="$BATS_TEST_TMPDIR/jqbin:$PATH" run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 3 ]
  [[ "$output" == *"jq failed"* ]]
}

@test "a re-run whose go test is killed fails at once" {
  fakego 'if [ $n -eq 2 ]; then "$real" "$@"; exit 137; fi; exec "$real" "$@"'
  pkg a 'func TestFlaky(t *testing.T) { if bump(t, "F") == 1 { t.Fatal("x") } }'
  PATH="$BATS_TEST_TMPDIR/bin:$PATH" run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 1 ]
  [[ "$output" == *"go test exited 137"* ]]
  [ "$(cat "$GTR_STATE/calls")" -eq 2 ]
}

@test "a passing duplicate name does not stop an unrelated flaky test's re-run" {
  pkg a 'func TestDup(t *testing.T) {}' 'func TestFlaky(t *testing.T) { if bump(t, "F") == 1 { t.Fatal("x") } }'
  printf 'package a_test\n\nimport "testing"\n\nfunc TestDup(t *testing.T) {}\n' > "$M/a/ext_test.go"
  run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 0 ]
  [[ "$output" == *"flaky: ex.com/m/a TestFlaky"* ]]
}

@test "GOFLAGS with a line break is refused" {
  pkg a 'func TestA(t *testing.T) { bump(t, "A") }'
  GOFLAGS=$'-mod=mod\n-run=^$' run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 2 ]
  GOFLAGS=$'-mod=mod\r-run=^$' run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 2 ]
  [ "$(runs a.A)" -eq 0 ]
}

@test "a jq failure while collecting failed subtests fails closed with exit 3" {
  mkdir -p "$BATS_TEST_TMPDIR/jqbin"
  printf '#!/bin/bash\ncase " $* " in *" -sc "*) exit 5 ;; esac\nexec %q "$@"\n' "$(command -v jq)" > "$BATS_TEST_TMPDIR/jqbin/jq"
  chmod +x "$BATS_TEST_TMPDIR/jqbin/jq"
  pkg a 'func TestFlaky(t *testing.T) { if bump(t, "F") == 1 { t.Fatal("x") } }'
  PATH="$BATS_TEST_TMPDIR/jqbin:$PATH" run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 3 ]
  [[ "$output" == *"jq failed collecting the failed subtests of TestFlaky"* ]]
}

@test "a jq failure while judging a re-run fails closed with exit 3" {
  mkdir -p "$BATS_TEST_TMPDIR/jqbin"
  printf '#!/bin/bash\ncase " $* " in *" --argjson "*) exit 5 ;; esac\nexec %q "$@"\n' "$(command -v jq)" > "$BATS_TEST_TMPDIR/jqbin/jq"
  chmod +x "$BATS_TEST_TMPDIR/jqbin/jq"
  pkg a 'func TestFlaky(t *testing.T) { if bump(t, "F") == 1 { t.Fatal("x") } }'
  PATH="$BATS_TEST_TMPDIR/jqbin:$PATH" run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 3 ]
  [[ "$output" == *"jq failed judging"* ]]
}

@test "a re-run killed after reporting its failure stops the run at once" {
  fakego 'if [ $n -eq 2 ]; then "$real" "$@"; exit 137; fi; exec "$real" "$@"'
  pkg a 'func TestT(t *testing.T) { if bump(t, "T") < 3 { t.Fatal("x") } }'
  PATH="$BATS_TEST_TMPDIR/bin:$PATH" run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 1 ]
  [ "$(cat "$GTR_STATE/calls")" -eq 2 ]
}

@test "a crash dump after unterminated output fails at once" {
  pkg a 'func TestFlaky(t *testing.T) { if bump(t, "F") == 1 { t.Fatal("x") } }' \
        'func TestMain(m *testing.M) { c := m.Run(); if c != 0 { os.Stdout.WriteString("cleanup..."); syscall.Kill(os.Getpid(), syscall.SIGQUIT); select {} }; os.Exit(c) }'
  run "$SCRIPT" -count=1 ./...
  [ "$status" -eq 1 ]
  [ "$(runs a.F)" -eq 1 ]
}

@test "-except leaves the named packages out and runs the rest, race-only ones too" {
  local real; real="$(command -v go)"
  mkdir -p "$BATS_TEST_TMPDIR/bin"
  printf '#!/bin/bash\n[ "$1" != test ] || printf "%%s\\n" "$*" >> "$GTR_STATE/argv"\nexec %q "$@"\n' "$real" > "$BATS_TEST_TMPDIR/bin/go"
  chmod +x "$BATS_TEST_TMPDIR/bin/go"
  pkg a 'func TestFlaky(t *testing.T) { if bump(t, "F") == 1 { t.Fatal("x") } }'
  pkg b 'func TestB(t *testing.T) { bump(t, "B"); t.Fatal("left out") }'
  pkg c 'func TestC(t *testing.T) { bump(t, "C"); t.Fatal("left out") }'
  pkg d 'func TestD(t *testing.T) { bump(t, "D") }'
  # Without -race, go list ./... does not name c or d.
  sed -i '1i //go:build race\n' c/*.go d/*.go
  PATH="$BATS_TEST_TMPDIR/bin:$PATH" run "$SCRIPT" -count=1 -race -except ./b -except ./c/ ./...
  [ "$status" -eq 0 ]
  [[ "$output" == *"flaky: ex.com/m/a TestFlaky"* ]]
  [ "$(sed -n 1p "$GTR_STATE/argv")" = "test -json -count=1 -race ex.com/m/a ex.com/m/d" ]
  [ "$(runs b.B)" -eq 0 ]
  [ "$(runs c.C)" -eq 0 ]
  [ "$(runs d.D)" -eq 1 ]
}

@test "-except with an unknown package exits 2 before any test runs" {
  pkg a 'func TestA(t *testing.T) { bump(t, "A") }'
  # Loads by name, but ./... does not include it.
  pkg testdata/hidden 'func TestH(t *testing.T) {}'
  local args want
  while IFS='|' read -r args want; do
    # shellcheck disable=SC2086
    run "$SCRIPT" -count=1 $args ./...
    [ "$status" -eq 2 ] || { echo "status $status for: $args"; return 1; }
    [[ "$output" == *"go-test-rerun: $want"* ]] || { echo "for $args: $output"; return 1; }
  done <<'TABLE'
-except ./nope|-except ./nope: not a package
-except ./testdata/hidden|-except ./testdata/hidden: not a package
-except ./a/...|-except takes a package directory
-except ex.com/m/a|-except takes a package directory
-except ./a|no packages left
TABLE
  [ "$(runs a.A)" -eq 0 ]
}

@test "-except without ./... exits 2" {
  pkg a 'func TestA(t *testing.T) { bump(t, "A") }'
  local args want
  while IFS='|' read -r args want; do
    # shellcheck disable=SC2086
    run "$SCRIPT" $args
    [ "$status" -eq 2 ] || { echo "status $status for: $args"; return 1; }
    [[ "$output" == *"go-test-rerun: $want"* ]] || { echo "for $args: $output"; return 1; }
  done <<'TABLE'
-except ./a ./a/|-except needs the package list to be exactly ./...
-except ./a ./... ./a/|-except needs the package list to be exactly ./...
-except ./a|no packages
./... -except|-except needs a value
TABLE
  [ "$(runs a.A)" -eq 0 ]
}

@test "-except stops when go list fails" {
  fakego 'if [ "$1 $2" = "list ./..." ]; then eval "$GTR_LIST"; fi; exec "$real" "$@"'
  pkg a 'func TestA(t *testing.T) { bump(t, "A") }'
  pkg b 'func TestB(t *testing.T) {}'
  local list
  # A failure after partial output, then a success that names nothing.
  for list in 'echo ex.com/m/a; exit 1' 'exit 0'; do
    GTR_LIST="$list" PATH="$BATS_TEST_TMPDIR/bin:$PATH" run "$SCRIPT" -count=1 -except ./b ./...
    [ "$status" -eq 3 ] || { echo "status $status for: $list"; return 1; }
    [[ "$output" == *"go-test-rerun: go list ./... "* ]] || { echo "for $list: $output"; return 1; }
  done
  [ "$(runs a.A)" -eq 0 ]
}
