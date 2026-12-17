# 0144: the race limit and the gate seccomp profile land now, separately

- **Source:** DR-066, question 2 (answered 2A, 2026-12-17)
- **Status:** Accepted
- **Applies to:** 0132, 0133

## Decision

The gates branch is split: the race limit, the seccomp profile and the duration checks go in one PR now, after a final cross-family review of that split. The base comparison (0143) follows in its own PR.

## Consequences

The epic's queued fixes, which wait on the race limit, can be re-dispatched once the split PR merges.
