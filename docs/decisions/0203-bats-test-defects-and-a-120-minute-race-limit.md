# 0203: bats test defects get the test-defect path, and race runs get 120 minutes a package

- **Source:** DR-092, answered 1A, 2A by default at 2026-12-28 23:00 UTC
- **Status:** Accepted

## Decision

1. **Bats flakes (1A).** Test-defect mode (record 0066) is extended to bats. A plan with `test_defect: true` may name one bats root test as `tests/arb/<file>.bats:<test name>`. The repeat check runs that single test 20 times at base and needs at least one failure, and 20 times at head and needs all to pass, in the gate container under the test semaphore, the same as for Go. The fix may change only that test's file. slice-check, the repeat script and the change check learn the bats form; the Go form is unchanged.
2. **Race limit (2A).** The gates' default race-run limit, per package, goes from 300 minutes to 120 minutes. Healthy runs of the slowest package take up to about 54 minutes, and earlier true hangs ran past four and a half hours, so 120 minutes ends a hang far sooner without failing a healthy slow run. Record 0202's item 4 (60 minutes) is superseded.

## Consequences

Both changes are built as ARB slices on main: first the bats test-defect path, then the race limit. Once the bats path is on main, the known bats flakes are fixed through it: the reaper tests in `tests/arb/gate-container.bats` as one group, the curl test in `tests/arb/trust-api.bats`, and the semaphore timing test in `tests/arb/gates.bats`. Until then, a gate run whose only failures are these tests is relaunched, and the journal says so.
