# 0183: the retry-after-restart fix is two dependent slices, store first

- **Source:** owner, DR-080 question 1 (A), 2026-12-24
- **Status:** Accepted

## Decision

Slice 1 (the store) adds the migration, the store methods and the engine port's new method signatures, proved by store contract tests. Slice 2 (the engine) depends on slice 1: retry and recovery use the durable budget and derive attempts from the invocation, with the root test and the restart and same-second tests. The one-R3-area rule for slices is unchanged.
