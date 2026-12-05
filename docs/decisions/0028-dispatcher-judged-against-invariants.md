# 0028: The reworked dispatcher is judged against its invariants

- **Source:** DR-007, question 7 (answered 7A, 2026-12-05)
- **Status:** Accepted
- **Applies to:** reviews of the ARB-epic dispatcher

## Decision

Astra 6.2 judges it. A finding blocks only as a step-by-step trace showing a broken invariant, a reachable state missing from the design note's tables, or an unsound recovery step. Anything else is a proposal for the owner.

## Consequences

The design note states the state model, invariants, accepted residuals and exit table before any code.
