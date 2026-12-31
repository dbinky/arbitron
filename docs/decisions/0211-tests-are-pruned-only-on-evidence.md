# 0211: tests are pruned only on evidence

- **Source:** the owner approved the design on 2026-12-31
- **Status:** Accepted

## Decision

A test may be removed, or merged into another, only when both hold:

1. It covers no statement block that the remaining tests leave uncovered, checked for the whole batch together.
2. The remaining tests catch every planted fault the old suite caught in the code under test.

A batch whose fault check cannot complete is not pruned. The evidence comes from `cmd/testprune` for Go tests and `scripts/ops/shell-prune.sh` for bats tests. Shell faults are written by hand as patches, at least one for each guard and exit path the removed tests exercise; the tool runs them but does not generate them. There is no quota for deletions.

The Go evidence does not yet meet rule 1 across packages: `testprune check` sees only the coverage of the package it is given, and gremlins runs only that package's tests. No Go test is pruned until both cover the packages that depend on each other.

Protected: tests for security, authorization, credentials, data loss, migrations, a named past defect, or an approved plan's root test. Removing one needs the owner's approval by name.

The first shell batch is a pilot. Its removals, faults planted and time saved are reported to the owner before the next batch starts.

## Consequences

Accepted cost: pruning is slow, because each batch needs coverage and planted-fault runs. Removals are approved by one of two routes. For this design's pruning batches, built by subagents (0216), each removal is listed with its evidence in the batch's record under `docs/evidence/pruning/`, a fresh reviewer reruns the checks, and a reviewer from another model family checks the pull request. Pruning done through ARB runs uses the approved plan's `ARB-ALLOW delete-test` steps. See Part B of [the design](../designs/2026-12-31-test-suite-size-and-frequency.md).
