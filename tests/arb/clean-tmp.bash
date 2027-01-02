# bats keeps every test's BATS_TEST_TMPDIR until the whole run ends, which can
# take hundreds of thousands of inodes. helpers.bash and plugin_skill.bash load
# this file, so that a suite empties a test's directory as soon as it passes (or
# skips). A suite with a teardown of its own calls clean_test_tmp as its last
# line. A few large suites of tests/ops and samples/ load this file too.

# clean_test_tmp: delete what is inside this test's directory. It keeps the
# files of a failed test (BATS_TEST_COMPLETED is empty then) and of a run with
# --no-tempdir-cleanup (BATS_TEMPDIR_CLEANUP is empty then). It never fails.
clean_test_tmp() {
  [ -n "${BATS_TEST_COMPLETED:-}" ] && [ -n "${BATS_TEMPDIR_CLEANUP:-}" ] || return 0
  # Only the directory bats made for this test, by its own name for it: a test
  # may have changed BATS_TEST_TMPDIR, or put a link where the directory was.
  local dir="${BATS_TEST_TMPDIR:-}"
  [ -n "${BATS_RUN_TMPDIR:-}" ] && [ "$dir" = "$BATS_RUN_TMPDIR/test/${BATS_SUITE_TEST_NUMBER:-}" ] || return 0
  [ -d "$dir" ] && [ ! -L "$dir" ] || return 0
  # The system's find and chmod: PATH may hold a test's stubs. find follows no
  # link. A directory the test left read-only is opened before find enters it.
  PATH=/usr/bin:/bin find "$dir" -xdev -type d ! -perm -700 -exec chmod u+rwx {} \; 2>/dev/null || true
  PATH=/usr/bin:/bin find "$dir" -xdev -mindepth 1 -delete 2>/dev/null || true
  # bats runs rm after the teardown, with this PATH, and fails the run without
  # it; a test's PATH may hold only tools that are now deleted.
  PATH="$PATH:/usr/bin:/bin"
}

teardown() { clean_test_tmp; }
