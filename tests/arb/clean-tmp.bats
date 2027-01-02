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

# inner [bats-arg]...: run the suite on stdin, its tests one after another and
# their names as written; "T <name>" starts a test.
inner() {
  { printf 'load "$HELPERS"\n'; sed 's/^T /@test /'; } > "$BATS_TEST_TMPDIR/s.bats"
  run env -u BATS_TEST_NAME_PREFIX TMPDIR="$BATS_TEST_TMPDIR/run" bats --jobs 1 "$@" "$BATS_TEST_TMPDIR/s.bats"
}

@test "a passed test's files are gone during the run, unless bats was told to keep them; a failed, interrupted or timed-out test's stay" {
  # The last two set what bats sets on an interrupt and on a timeout, once the
  # body has finished.
  local suite='T "passes" { mkdir "$BATS_TEST_TMPDIR/d"; : > "$BATS_TEST_TMPDIR/d/f"; }
T "fails" { : > "$BATS_TEST_TMPDIR/evidence"; false; }
T "interrupted" { : > "$BATS_TEST_TMPDIR/evidence"; BATS_INTERRUPTED=true; }
T "timed out" { : > "$BATS_TEST_TMPDIR/evidence"; BATS_TIMED_OUT=1; }
T "look" { (cd "$BATS_RUN_TMPDIR/test" && find 1 2 3 4 -mindepth 1) | sort > "$OUT/left"; }'
  inner <<<"$suite"
  [ "$status" -eq 1 ]
  [[ "$output" == *"not ok 2 fails"* ]]
  [ "$(cat "$OUT/left")" = $'2/evidence\n3/evidence\n4/evidence' ]
  inner --no-tempdir-cleanup <<<"$suite"
  [ "$(cat "$OUT/left")" = $'1/d\n1/d/f\n2/evidence\n3/evidence\n4/evidence' ]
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
T "test directory swapped for a link" {
  mkdir -p "$OUT/parent/$BATS_SUITE_TEST_NUMBER"
  : > "$OUT/parent/$BATS_SUITE_TEST_NUMBER/precious"
  # Puts bats'"'"' directory back once the cleanup has run.
  teardown() { clean_test_tmp; rm "$BATS_RUN_TMPDIR/test"; mv "$BATS_RUN_TMPDIR/real" "$BATS_RUN_TMPDIR/test"; }
  mv "$BATS_RUN_TMPDIR/test" "$BATS_RUN_TMPDIR/real"
  ln -s "$OUT/parent" "$BATS_RUN_TMPDIR/test"
}
T "variable points elsewhere" { BATS_TEST_TMPDIR="$OUT/outside"; }
T "variable empty" { BATS_TEST_TMPDIR=; cd "$OUT/outside"; }
T "variable unset" { unset BATS_TEST_TMPDIR; cd "$OUT/outside"; }
T "number unset, variable on the directory of all tests" {
  mkdir "$BATS_RUN_TMPDIR/test/other"
  : > "$BATS_RUN_TMPDIR/test/other/evidence"
  # Gives bats its number back once the cleanup has run.
  number=$BATS_SUITE_TEST_NUMBER
  teardown() { clean_test_tmp; BATS_SUITE_TEST_NUMBER=$number; }
  BATS_TEST_TMPDIR="$BATS_RUN_TMPDIR/test/"
  unset BATS_SUITE_TEST_NUMBER
}
T "PATH holds only tools from the directory" {
  mkdir "$BATS_TEST_TMPDIR/bin"
  ln -s "$(command -v rm)" "$BATS_TEST_TMPDIR/bin/rm"
  PATH="$BATS_TEST_TMPDIR/bin"
  rm -f no-such-file
}
T "read-only PATH in the directory" {
  mkdir "$BATS_TEST_TMPDIR/bin"
  ln -s "$(command -v rm)" "$BATS_TEST_TMPDIR/bin/rm"
  PATH="$BATS_TEST_TMPDIR/bin"
  readonly PATH
}
T "no PATH under set -u" { set -u; unset PATH; }
T "a function named find" {
  : > "$BATS_TEST_TMPDIR/f"
  find() { : > "$OUT/find-called"; }
}
T "look" {
  cd "$BATS_RUN_TMPDIR/test"
  find [0-9]* other -mindepth 1 2>/dev/null | sort > "$OUT/left" || true
  stat -c %a 1/ro > "$OUT/mode"
  # So that bats can remove its run directory.
  chmod -R u+rwX .
}'
  local mode
  mode="$(stat -c %a "$OUT/outside/ro")"
  chmod 700 "$OUT/outside/ro"
  [ "$status" -eq 0 ]
  # bats itself runs rm after the teardown, with the test's PATH.
  [[ "$output" != *"command not found"* ]]
  [ "$mode" = 500 ]
  [ -e "$OUT/outside/ro/precious" ]
  [ -e "$OUT/parent/3/precious" ]
  [ ! -e "$OUT/find-called" ]
  # Left as they were: the read-only directories (and their mode), the directory
  # of no test, and what a read-only PATH needs.
  [ "$(cat "$OUT/mode")" = 500 ]
  [ "$(cat "$OUT/left")" = $'1/ro\n1/ro/deeper\n1/ro/deeper/f\n1/shut\n9/bin\n9/bin/rm\nother/evidence' ]
}
