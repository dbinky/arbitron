# 0143: the scripts gate excuses a base failure only in an unchanged suite file

- **Source:** DR-066, question 1 (answered 1A, 2026-12-17)
- **Status:** Accepted
- **Applies to:** 0133

## Decision

A failing script suite is compared with the base only if its file is byte-identical at base and head; then its failures at both are excused, by name, as before. If the branch changed the suite file, every failure in it fails the gate. A `*_test.sh` is excused only if its file is unchanged and it also fails at base.

## Consequences

A slice that edits a suite that already has a failing test must fix that test too. A crafted test name can no longer help, since the file is the base's own.
