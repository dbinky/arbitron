# 0024: An owner request takes effect once per cycle

- **Source:** DR-007, question 3 (answered 3A, 2026-12-05)
- **Status:** Accepted
- **Applies to:** the ARB-epic dispatcher's requests

## Decision

Each cycle reads the requests folder once, under its lock. A replan written later can be followed by at most one more launch or merge in that cycle; the orchestrator cancels a launch it does not want.

## Consequences

At most one slice run spent after a replan. The cycle no longer rescans requests at several points.
