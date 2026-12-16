#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers

# A script that defers for maintenance exits 3, which fails its node. The
# workflow's error route asks maint-check whether the flag is set: only then
# does it wait and retry the step; any other failure ends the run.
setup() {
  arb_setup
  isolate_path
  export HOME="$T/home"
  mkdir -p "$HOME"
}

@test "no flag: maintenance false" {
  run_lib maint-check.sh '{"workspace": "/w"}'
  [ "$status" -eq 0 ]
  [ "$output" = '{"maintenance":false}' ]
}

@test "the flag set: maintenance true" {
  mkdir -p "$HOME/.arbitron"; : > "$HOME/.arbitron/maintenance"
  run_lib maint-check.sh '{"workspace": "/w"}'
  [ "$status" -eq 0 ]
  [ "$output" = '{"maintenance":true}' ]
}

@test "the same predicate as every guarded writer ([ -e ]): a directory counts, a dangling symlink does not" {
  mkdir -p "$HOME/.arbitron/maintenance"
  run_lib maint-check.sh '{}'
  [ "$output" = '{"maintenance":true}' ]
  rmdir "$HOME/.arbitron/maintenance"; ln -s "$T/missing" "$HOME/.arbitron/maintenance"
  run_lib maint-check.sh '{}'
  [ "$output" = '{"maintenance":false}' ]
}

@test "arguments are refused: exit 2, nothing printed" {
  run_lib maint-check.sh '{}' --anything
  [ "$status" -eq 2 ]
  [ -z "$output" ]
}
