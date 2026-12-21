# 0152: a maintenance hold wins over a stale retry

- **Source:** DR-073, question 1 (answered 1A, 2026-12-21, by the owner)
- **Status:** Accepted
- **Applies to:** 0148; the ENGINE-retry-one-walker slice

## Decision

The maintenance-hold check stays first. During a hold every retry, stale or not, is refused with ErrMaintenanceHold and nothing else is checked. A stale caller learns it is stale (ErrNotFailed) on its next attempt after the hold lifts.

## Consequences

- The retry plan's contract states this order, and a test pins it: a hold set after the winner's refailure gives the stale caller ErrMaintenanceHold, with no writes.
