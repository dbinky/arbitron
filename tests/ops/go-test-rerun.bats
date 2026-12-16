#!/usr/bin/env bats
# Tests for scripts/ops/go-test-rerun.sh: run `go test -json` with the given
# flags and packages, and when tests fail, re-run each failing top-level test
# alone, up to three times. A test fails the run only if it fails every time
# (the rule the ARB gates use, decision 0063). A package that fails with no
# failing test (a build error, a panic outside a test, a timeout), more than
# ten failing tests, or a `go test` that fails without saying why, fails at
# once with no re-runs. A stub `go` stands in for the real one.

setup() {
  SCRIPT="$BATS_TEST_DIRNAME/../../scripts/ops/go-test-rerun.sh"
  STUB="$BATS_TEST_TMPDIR/stub"
  mkdir -p "$STUB/bin"
  export STUB
  cat > "$STUB/bin/go" <<'EOF'
#!/bin/bash
# The stub go: the full run prints $STUB/full.json and exits with $STUB/full.rc;
# a re-run (-run ^Name$) takes the next word of $STUB/rerun-<Name>.
printf '%s\n' "$*" >> "$STUB/calls"
run=""; pkg=""
while [ $# -gt 0 ]; do
  case "$1" in -run) run="$2"; shift ;; -*) ;; *) pkg="$1" ;; esac
  shift
done
if [ -z "$run" ]; then cat "$STUB/full.json"; exit "$(cat "$STUB/full.rc")"; fi
name="${run#^}"; name="${name%\$}"
f="$STUB/rerun-$name"
r="$(head -n 1 "$f")"; sed -i 1d "$f"
printf '{"Action":"%s","Package":"%s","Test":"%s"}\n' "$r" "$pkg" "$name"
[ "$r" = pass ]
EOF
  chmod +x "$STUB/bin/go"
  export PATH="$STUB/bin:$PATH"
  : > "$STUB/calls"
}

# ev <action> <package> [test]: one go test -json event.
ev() {
  if [ -n "${3:-}" ]; then printf '{"Action":"%s","Package":"%s","Test":"%s"}\n' "$1" "$2" "$3"
  else printf '{"Action":"%s","Package":"%s"}\n' "$1" "$2"; fi
}
full() { cat > "$STUB/full.json"; echo "$1" > "$STUB/full.rc"; }
reruns() { : > "$STUB/calls.tmp"; n="$1"; shift; printf '%s\n' "$@" > "$STUB/rerun-$n"; }
rerun_calls() { grep -c -- '-run' "$STUB/calls" || true; }

@test "a passing run exits 0 and re-runs nothing" {
  { ev pass ex/a TestA; ev pass ex/a; } | full 0
  run "$SCRIPT" -timeout 30m ./...
  [ "$status" -eq 0 ]
  [ "$(rerun_calls)" -eq 0 ]
  grep -qxF -- 'test -json -timeout 30m ./...' "$STUB/calls"
}

@test "a test that fails once and then passes alone is flaky: exit 0" {
  { ev fail ex/a TestA; ev fail ex/a; } | full 1
  reruns TestA pass
  run "$SCRIPT" -timeout 30m ./...
  [ "$status" -eq 0 ]
  [[ "$output" == *"flaky: ex/a TestA"* ]]
  [ "$(rerun_calls)" -eq 1 ]
}

@test "a test that fails every one of its three re-runs fails the run" {
  { ev fail ex/a TestA; ev fail ex/a; } | full 1
  reruns TestA fail fail fail
  run "$SCRIPT" ./...
  [ "$status" -eq 1 ]
  [[ "$output" == *"failed every time: ex/a TestA"* ]]
  [ "$(rerun_calls)" -eq 3 ]
}

@test "re-runs stop at the first pass" {
  { ev fail ex/a TestA; ev fail ex/a; } | full 1
  reruns TestA fail pass fail
  run "$SCRIPT" ./...
  [ "$status" -eq 0 ]
  [ "$(rerun_calls)" -eq 2 ]
}

@test "a re-run uses the test's own package, -count=1 and the original flags" {
  { ev fail example.com/m/cmd/x TestA; ev fail example.com/m/cmd/x; } | full 1
  reruns TestA pass
  run "$SCRIPT" -count=1 -timeout 90m ./adapter/y/ ./cmd/x/
  [ "$status" -eq 0 ]
  grep -qxF -- 'test -json -count=1 -timeout 90m ./adapter/y/ ./cmd/x/' "$STUB/calls"
  grep -qxF -- 'test -json -timeout 90m -count=1 -run ^TestA$ example.com/m/cmd/x' "$STUB/calls"
}

@test "a failing subtest re-runs its top-level test once" {
  { ev fail ex/a 'TestA/one'; ev fail ex/a 'TestA/two'; ev fail ex/a TestA; ev fail ex/a; } | full 1
  reruns TestA pass
  run "$SCRIPT" ./...
  [ "$status" -eq 0 ]
  [ "$(rerun_calls)" -eq 1 ]
}

@test "one real failure among flaky ones fails the run" {
  { ev fail ex/a TestA; ev fail ex/b TestB; ev fail ex/a; ev fail ex/b; } | full 1
  reruns TestA pass
  reruns TestB fail fail fail
  run "$SCRIPT" ./...
  [ "$status" -eq 1 ]
  [[ "$output" == *"flaky: ex/a TestA"* ]]
  [[ "$output" == *"failed every time: ex/b TestB"* ]]
}

@test "a package that fails with no failing test fails at once, with no re-runs" {
  { ev fail ex/a TestA; ev fail ex/a; ev fail ex/b; } | full 1
  reruns TestA pass
  run "$SCRIPT" ./...
  [ "$status" -eq 1 ]
  [[ "$output" == *"ex/b failed outside any test"* ]]
  [ "$(rerun_calls)" -eq 0 ]
}

@test "more than ten failing tests fail at once, with no re-runs" {
  { for i in 1 2 3 4 5 6 7 8 9 10 11; do ev fail ex/a "Test$i"; done; ev fail ex/a; } | full 1
  run "$SCRIPT" ./...
  [ "$status" -eq 1 ]
  [[ "$output" == *"11 failing tests"* ]]
  [ "$(rerun_calls)" -eq 0 ]
}

@test "ten failing tests are each re-run" {
  { for i in 1 2 3 4 5 6 7 8 9 10; do ev fail ex/a "Test$i"; done; ev fail ex/a; } | full 1
  for i in 1 2 3 4 5 6 7 8 9 10; do reruns "Test$i" pass; done
  run "$SCRIPT" ./...
  [ "$status" -eq 0 ]
  [ "$(rerun_calls)" -eq 10 ]
}

@test "go test failing with no fail event fails the run" {
  ev pass ex/a TestA | full 2
  run "$SCRIPT" ./...
  [ "$status" -eq 1 ]
  [[ "$output" == *"no failing test"* ]]
  [ "$(rerun_calls)" -eq 0 ]
}

@test "a passing run that still exits non-zero fails" {
  { ev pass ex/a TestA; ev pass ex/a; } | full 1
  run "$SCRIPT" ./...
  [ "$status" -eq 1 ]
}

@test "the test output is printed, not the JSON" {
  { printf '{"Action":"output","Package":"ex/a","Test":"TestA","Output":"--- FAIL: TestA\\n"}\n'; ev fail ex/a TestA; ev fail ex/a; } | full 1
  reruns TestA pass
  run "$SCRIPT" ./...
  [[ "$output" == *"--- FAIL: TestA"* ]]
  [[ "$output" != *'"Action"'* ]]
}

@test "a test name that is not a plain Go identifier fails the run, never re-run" {
  { ev fail ex/a 'Test$(touch x)'; ev fail ex/a; } | full 1
  run "$SCRIPT" ./...
  [ "$status" -eq 1 ]
  [ "$(rerun_calls)" -eq 0 ]
}

@test "a re-run drops the caller's -count N for -count=1" {
  { ev fail ex/a TestA; ev fail ex/a; } | full 1
  reruns TestA pass
  run "$SCRIPT" -count 5 ./...
  [ "$status" -eq 0 ]
  grep -qxF -- 'test -json -count 5 ./...' "$STUB/calls"
  grep -qxF -- 'test -json -count=1 -run ^TestA$ ex/a' "$STUB/calls"
}

@test "the caller's -run flag is refused" {
  run "$SCRIPT" -run TestA ./...
  [ "$status" -eq 2 ]
  [ ! -s "$STUB/calls" ]
}
