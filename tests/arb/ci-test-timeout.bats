#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

@test "the CI go test run gives each package sixty minutes" {
  cd "$BATS_TEST_DIRNAME/../.."
  run --separate-stderr make --no-print-directory -n -o check-ui-fresh test-go-fresh-ui
  [ "$status" -eq 0 ]
  set -- scripts/ops/go-test-rerun.sh -timeout 60m ./...
  grep -Fxq -- "$*" <<< "$output"
  [[ "$output" != *"-timeout 30m"* ]]
}

@test "the local test target keeps its thirty minute limit" {
  cd "$BATS_TEST_DIRNAME/../.."
  run --separate-stderr make --no-print-directory -n test
  [ "$status" -eq 0 ]
  [ "$output" = "go test -timeout 30m ./..." ]
}

# The tests below run the recipes for real, with git and go stubbed on PATH:
# -o ui leaves only the freshness check and the go run, and no go test starts.
# stubs <git-status-output>: go logs each `test` call to $CALLS and answers it
# with $GO_BODY, a shell fragment that sees the call number as $n.
stubs() {
  cd "$BATS_TEST_DIRNAME/../.."
  export CALLS="$BATS_TEST_TMPDIR/calls" GIT_OUT="$1"
  mkdir -p "$BATS_TEST_TMPDIR/bin"
  : > "$CALLS"
  printf '#!/bin/sh\nprintf "%%s" "$GIT_OUT"\n' > "$BATS_TEST_TMPDIR/bin/git"
  cat > "$BATS_TEST_TMPDIR/bin/go" <<'GO'
#!/bin/sh
[ "$1" = env ] && exit 0
echo "$*" >> "$CALLS"
n=$(($(wc -l < "$CALLS")))
eval "$GO_BODY"
GO
  chmod +x "$BATS_TEST_TMPDIR/bin/git" "$BATS_TEST_TMPDIR/bin/go"
  PATH="$BATS_TEST_TMPDIR/bin:$PATH"
}

# event <action> [test]: one go test -json event, as the go stub prints it.
event() {
  printf '{"Action":"%s","Package":"example.com/m"%s}\n' "$1" "${2:+,\"Test\":\"$2\"}"
}

@test "a stale embedded dist stops the CI run before go test starts" {
  stubs " M adapter/dashboard/dist/index.html"
  export GO_BODY='exit 0'
  run make --no-print-directory -o ui test-go-fresh-ui
  [ "$status" -ne 0 ]
  [[ "$output" == *"adapter/dashboard/dist is stale"* ]]
  [ ! -s "$CALLS" ]
}

@test "a flaky test's re-run gets the same sixty minutes as the full CI run" {
  stubs ""
  GO_BODY="if [ \$n -eq 1 ]; then
    echo '$(event run TestF)'; echo '$(event fail TestF)'; echo '$(event fail)'; exit 1
  fi
  echo '$(event run TestF)'; echo '$(event pass TestF)'; echo '$(event pass)'"
  export GO_BODY
  run make --no-print-directory -o ui test-go-fresh-ui
  [ "$status" -eq 0 ]
  [ "$(sed -n 1p "$CALLS")" = "test -json -timeout 60m ./..." ]
  [ "$(sed -n 2p "$CALLS")" = 'test -json -timeout 60m -count=1 -run ^TestF$ example.com/m' ]
  [ "$(wc -l < "$CALLS")" -eq 2 ]
}

@test "a package that reaches the CI limit fails the run with no re-run" {
  stubs ""
  GO_BODY="echo '$(event run TestSlow)'
  echo '{\"Action\":\"output\",\"Package\":\"example.com/m\",\"Output\":\"panic: test timed out after 1h0m0s\\\\n\"}'
  echo '$(event fail)'; exit 1"
  export GO_BODY
  run make --no-print-directory -o ui test-go-fresh-ui
  [ "$status" -ne 0 ]
  [[ "$output" == *"panicked or raced: not re-run"* ]]
  [ "$(wc -l < "$CALLS")" -eq 1 ]
}

@test "the whole CI gate runs go with sixty minutes and keeps the browser limit at ninety" {
  cd "$BATS_TEST_DIRNAME/../.."
  run --separate-stderr make --no-print-directory -n test-gate
  [ "$status" -eq 0 ]
  [ "$(grep -c -- 'go-test-rerun\.sh -timeout 60m \./\.\.\.$' <<< "$output")" -eq 1 ]
  [ "$(grep -c -- '-timeout 90m$' <<< "$output")" -eq 1 ]
  [[ "$output" != *"-timeout 30m"* ]]
}
