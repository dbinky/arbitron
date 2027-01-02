#!/usr/bin/env bats
# tests/arb/clean-tmp.bash: a suite that loads the helpers deletes a passed
# test's temporary files as it goes. Each test runs a small generated suite
# through bats and looks at it from a later test of that suite, while the run's
# temporary directory still exists.

bats_require_minimum_version 1.5.0

load helpers

setup() {
  export HELPERS="$BATS_TEST_DIRNAME/helpers" OUT="$BATS_TEST_TMPDIR/out"
  mkdir -p "$OUT" "$BATS_TEST_TMPDIR/run"
}

# inner [bats-arg]...: run the suite on stdin; "T <name>" starts a test.
inner() {
  { printf 'load "$HELPERS"\n'; sed 's/^T /@test /'; } > "$BATS_TEST_TMPDIR/s.bats"
  run env TMPDIR="$BATS_TEST_TMPDIR/run" bats "$@" "$BATS_TEST_TMPDIR/s.bats"
}

# The last test of both suites: what is left of tests 1 and 2.
LOOK='T "look" {
  (cd "$BATS_RUN_TMPDIR/test" && find 1 2 -mindepth 1) | sort > "$OUT/left"
}'

@test "a passed test's files are gone during the run, unless bats was told to keep them; a failed test's stay" {
  local suite='T "passes" { mkdir "$BATS_TEST_TMPDIR/d"; : > "$BATS_TEST_TMPDIR/d/f"; }
T "fails" { : > "$BATS_TEST_TMPDIR/evidence"; false; }
'"$LOOK"
  inner <<<"$suite"
  [ "$status" -eq 1 ]
  [[ "$output" == *"not ok 2 fails"* ]]
  [ "$(cat "$OUT/left")" = 2/evidence ]
  inner --no-tempdir-cleanup <<<"$suite"
  [ "$(cat "$OUT/left")" = $'1/d\n1/d/f\n2/evidence' ]
}

@test "the cleanup deletes nothing outside the test's own directory and never fails a passed test" {
  mkdir -p "$OUT/outside/ro"
  : > "$OUT/outside/ro/precious"
  chmod 500 "$OUT/outside/ro"
  inner <<<'T "links out and read-only directories" {
  ln -s "$OUT/outside" "$BATS_TEST_TMPDIR/dir-link"
  ln -s "$OUT/outside/ro/precious" "$BATS_TEST_TMPDIR/file-link"
  mkdir -p "$BATS_TEST_TMPDIR/ro/deeper" "$BATS_TEST_TMPDIR/shut/in"
  : > "$BATS_TEST_TMPDIR/ro/deeper/f"
  chmod 500 "$BATS_TEST_TMPDIR/ro/deeper" "$BATS_TEST_TMPDIR/ro"
  chmod 000 "$BATS_TEST_TMPDIR/shut"
}
T "own directory swapped for a link" {
  rmdir "$BATS_TEST_TMPDIR"
  ln -s "$OUT/outside" "$BATS_TEST_TMPDIR"
}
T "variable points elsewhere" { BATS_TEST_TMPDIR="$OUT/outside"; }
T "variable empty" { BATS_TEST_TMPDIR=; cd "$OUT/outside"; }
T "variable unset" { unset BATS_TEST_TMPDIR; cd "$OUT/outside"; }
T "PATH holds only tools from the directory" {
  mkdir "$BATS_TEST_TMPDIR/bin"
  ln -s "$(command -v rm)" "$BATS_TEST_TMPDIR/bin/rm"
  PATH="$BATS_TEST_TMPDIR/bin"
  rm -f no-such-file
}
'"$LOOK"
  local mode
  mode="$(stat -c %a "$OUT/outside/ro")"
  chmod 700 "$OUT/outside/ro"
  [ "$status" -eq 0 ]
  # bats itself runs rm after the teardown, with the test's PATH.
  [[ "$output" != *"command not found"* ]]
  [ "$mode" = 500 ]
  [ -e "$OUT/outside/ro/precious" ]
  # Test 1 is emptied; test 2 is now only the link.
  [ ! -s "$OUT/left" ]
}
