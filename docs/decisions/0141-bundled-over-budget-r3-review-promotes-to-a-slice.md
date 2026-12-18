# 0141: an over-budget review of a bundled R3 pass promotes the fix to ARB-slice

- **Source:** DR-065, question 1 (answered 1A, 2026-12-17)
- **Status:** Accepted
- **Applies to:** 0109; the bundled ARB-fix

## Decision

When GPT's review of a bundled ARB-fix R3 pass returns more must-fix findings than fix_budget, the run takes the `promote` route to `end-promote`, which records the outcome `promote_to_slice`, as in the live graph. The owner then re-plans the fix as a larger ARB-slice. That slice gets its own review and, being R3 with one family, its own stop and decision request.

## Consequences

The bundled and live graphs stay the same on this route; 0109 is read with this case as an explicit exception.
