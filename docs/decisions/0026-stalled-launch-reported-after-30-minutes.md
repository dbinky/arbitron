# 0026: A launch with no child is reported as stalled after 30 minutes

- **Source:** DR-007, question 5 (answered 5A, 2026-12-05)
- **Status:** Accepted
- **Applies to:** the ARB-epic dispatcher

## Decision

A launch whose child has not appeared after 30 minutes, or at once if its spawning run has ended, stops the cycle with launch_stalled, naming the attempt, token, spawning run and recovery step.

## Consequences

A stall is reported instead of waiting forever.
