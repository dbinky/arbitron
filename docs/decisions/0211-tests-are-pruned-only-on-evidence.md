# 0211: tests are pruned only on evidence

- **Source:** the owner approved the design on 2026-12-31
- **Status:** Accepted

## Decision

A test may be removed, or merged into another, only when both hold:

1. It covers no statement block that the remaining tests leave uncovered, checked for the whole batch together.
2. The remaining tests catch every planted fault the old suite caught in the code under test.

A batch whose fault check cannot complete is not pruned. The evidence comes from `cmd/testprune` for Go tests and `scripts/ops/shell-prune.sh` for bats tests. There is no quota for deletions.

Protected: tests for security, authorization, credentials, data loss, migrations, a named past defect, or an approved plan's root test. Removing one needs the owner's approval by name.

The first shell batch is a pilot. Its removals, faults planted and time saved are reported to the owner before the next batch starts.

## Consequences

Accepted cost: pruning is slow, because each batch needs coverage and planted-fault runs. Removals still go through the approved plan's `ARB-ALLOW delete-test` steps and a judge from another model family. See Part B of [the design](../designs/2026-12-31-test-suite-size-and-frequency.md).
