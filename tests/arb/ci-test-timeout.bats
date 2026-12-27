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
