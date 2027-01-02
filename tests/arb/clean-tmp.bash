# bats keeps every test's BATS_TEST_TMPDIR until the whole run ends, which can
# take hundreds of thousands of inodes. helpers.bash and plugin_skill.bash load
# this file, so that a suite empties a test's directory as soon as it passes (or
# skips). A suite with a teardown of its own calls clean_test_tmp as its last
# line. A few large suites of tests/ops and samples/ load this file too.
#
# It guards against accidents, not against a test built to defeat it (a race, a
# mount). It only deletes, follows no link and changes no mode, so what a test
# left read-only stays until bats removes the run directory, as without this.

# bats loads this file after it has made the test's directory and before setup
# and the test body run: what it made is what may be emptied.
_clean_dir=${BATS_TEST_TMPDIR-} _clean_num=${BATS_SUITE_TEST_NUMBER-}

# clean_test_tmp: delete what is inside this test's directory. It keeps the
# files of a failed, interrupted or timed-out test and of a run with
# --no-tempdir-cleanup (BATS_TEMPDIR_CLEANUP is empty then). It never fails.
clean_test_tmp() {
  [ -n "${BATS_TEST_COMPLETED-}" ] && [ -n "${BATS_TEMPDIR_CLEANUP-}" ] || return 0
  [ -z "${BATS_INTERRUPTED+set}${BATS_TIMED_OUT+set}" ] || return 0
  # With a time limit, bats' watchdog could fail the test while this deletes.
  [ -z "${BATS_TEST_TIMEOUT-}" ] || return 0
  # Both names are still what they were, and have the shape bats gives them.
  [[ ${_clean_num-} =~ ^[0-9]+$ && ${BATS_SUITE_TEST_NUMBER-} == "$_clean_num" &&
    ${BATS_TEST_TMPDIR-} == "${_clean_dir-}" ]] || return 0
  # A run directory moved and linked back: bats removes only the link.
  [[ ${BATS_RUN_TMPDIR-} == /* ]] && [ ! -L "$BATS_RUN_TMPDIR" ] || return 0
  local tests="$BATS_RUN_TMPDIR/test"
  [ "$_clean_dir" = "$tests/$_clean_num" ] && [ ! -L "$tests" ] && [ ! -L "$_clean_dir" ] || return 0
  # bats runs rm after the teardown, with this PATH, and fails the run without
  # it, and a test's PATH may hold only tools that are about to go. So keep
  # everything if PATH is read-only.
  # shellcheck disable=SC2123,SC2030 # tried in a subshell, which takes the error
  (PATH="${PATH-}") 2>/dev/null || return 0
  # By its full path: PATH may hold a test's stubs.
  /usr/bin/find "$_clean_dir" -xdev -mindepth 1 -delete 2>/dev/null || true
  # shellcheck disable=SC2031
  PATH="${PATH:+$PATH:}/usr/bin:/bin"
}

teardown() { clean_test_tmp; }
