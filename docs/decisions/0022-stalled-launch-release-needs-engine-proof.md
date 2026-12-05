# 0022: A stalled launch's reservations are released only with engine proof

- **Source:** DR-007, question 1 (answered 1A, 2026-12-05)
- **Status:** Accepted
- **Applies to:** the ARB-epic dispatcher; admission release

## Decision

A reservation held by a launch that never produced a child is released by hand only once the engine reports that the spawning run's walker has stopped and no spawn is in progress (the server hold's walker report). Until that report exists, a stalled launch keeps its reservations: they lower capacity and are reported, never released by hand.

## Consequences

The walker report is built with the server hold. Until it ships, a stall costs capacity, not correctness.
