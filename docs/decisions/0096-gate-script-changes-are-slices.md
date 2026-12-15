# 0096: Changes to the gate scripts go through ARB-slice with the owner's approval

- **Source:** DR-036, question 2 (answered 2A, 2026-12-15)
- **Status:** Accepted
- **Applies to:** scripts/arb/lib and @lib/arb

## Decision

A change to the gate scripts is an ordinary ARB-slice. Its gates run from the trusted copy on the target, never from the run's branch, so a change does not judge itself. Shared-library changes are an approval area: the owner approves before merge. Live copies change only through the mirror and promotion.

## Consequences

A slice per gate change; the owner sees each one.
