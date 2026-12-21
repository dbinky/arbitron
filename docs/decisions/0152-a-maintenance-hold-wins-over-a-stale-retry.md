# 0152: a maintenance hold wins over a stale retry

- **Source:** DR-073, question 1 (answered 1A, 2026-12-21, by the owner)
- **Status:** Accepted
- **Applies to:** 0148; the ENGINE-retry-one-walker slice

## Decision

The maintenance-hold check stays first. During a hold every retry, stale or not, is refused with ErrMaintenanceHold and nothing else is checked. The stale call itself gets the hold error. A later call is a fresh `Retry`: it samples the current generation again, and succeeds if the run is still failed and eligible (0148).

## Consequences

- Scope (clarified 2026-12-21 after the plan judge of run 7464e3ea; the decision is unchanged): `Retry`'s existing checks keep their order and errors (authorization, the initial failed state, group-task immutability, then the hold). The hold takes precedence over the new checks made under `walkersMu`, the locked state and generation checks.

- The retry plan's contract states this order, and a test pins it: a hold set after the winner's refailure gives the stale caller ErrMaintenanceHold, with no writes.
