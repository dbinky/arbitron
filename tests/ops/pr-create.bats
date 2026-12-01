#!/usr/bin/env bats
# Tests for scripts/ops/pr-create.sh: a PR's title and body are scanned before
# the PR exists, because creating it publishes them.

setup() {
  SCRIPT="$BATS_TEST_DIRNAME/../../scripts/ops/pr-create.sh"
  export ARB_REDACT_DENYLIST="$BATS_TEST_TMPDIR/deny"
  printf 'AcmeSecretProj\n' > "$ARB_REDACT_DENYLIST"
  STUB="$BATS_TEST_TMPDIR/bin"; mkdir -p "$STUB"
  export GH_LOG="$BATS_TEST_TMPDIR/gh.log"
  printf '#!/bin/sh\nprintf "%%s\\n" "$*" >> "$GH_LOG"\necho https://example.com/pr/1\n' > "$STUB/gh"
  chmod +x "$STUB/gh"
  export PATH="$STUB:$PATH"
  BODY="$BATS_TEST_TMPDIR/body.md"
}

@test "a clean PR is created with the given arguments" {
  echo "Adds the thing." > "$BODY"
  run "$SCRIPT" --title "feat: thing" --body-file "$BODY" --base main
  [ "$status" -eq 0 ]
  grep -q -- "pr create --title feat: thing --body-file $BODY --base main" "$GH_LOG"
}

@test "a finding in the body stops creation" {
  echo "Notes from AcmeSecretProj." > "$BODY"
  run "$SCRIPT" --title "feat: thing" --body-file "$BODY"
  [ "$status" -eq 1 ]
  [ ! -s "$GH_LOG" ]
  [[ "$output" != *"AcmeSecretProj"* ]]
}

@test "a finding in the title stops creation" {
  echo "fine" > "$BODY"
  run "$SCRIPT" --title "fix for 10.1.2.3" --body-file "$BODY"
  [ "$status" -eq 1 ]
  [ ! -s "$GH_LOG" ]
}

@test "a missing denylist stops creation" {
  export ARB_REDACT_DENYLIST="$BATS_TEST_TMPDIR/none"
  echo "fine" > "$BODY"
  run "$SCRIPT" --title "t" --body-file "$BODY"
  [ "$status" -ne 0 ]
  [ ! -s "$GH_LOG" ]
}

@test "title and body file are required" {
  run "$SCRIPT" --title "t"
  [ "$status" -eq 2 ]
  run "$SCRIPT" --body-file "$BODY"
  [ "$status" -eq 2 ]
}
