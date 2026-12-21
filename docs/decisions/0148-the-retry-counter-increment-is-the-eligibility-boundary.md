# 0148: the retry counter's increment is the eligibility boundary

- **Source:** DR-069, question 1 (answered 1A, 2026-12-21, by the owner)
- **Status:** Accepted
- **Applies to:** the ENGINE-retry-one-walker slice

## Decision

A retry samples the per-run retry counter first, without waiting. A sample taken before a winning retry raises the counter is stale once that retry succeeds, and is refused. A sample taken after it sees the new value and is judged by the run's state: still running is refused; the newer failure is eligible. The deterministic test holds the winner before the increment.

## Consequences

- The retry plan is revised to this wording and built. If its critic finds a fourth edge, it returns to the owner.
