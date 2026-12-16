# 0096: Changes to the gate scripts go through ARB-slice with the owner's approval

- **Source:** DR-036, question 2 (answered 2A, 2026-12-15)
- **Status:** Accepted
- **Amended by:** 0108 (DR-044, answered): the owner approves no merges, including shared-library changes; the orchestrator merges once gates pass, cross-family judges approve and CI is green.
- **Applies to:** scripts/arb/lib and @lib/arb

## Decision

A change to the gate scripts is an ordinary ARB-slice. Its gates run from the trusted copy on the target, never from the run's branch, so a change does not judge itself. Shared-library changes are an approval area: the owner approves before merge. Live copies change only through the mirror and promotion.

## Consequences

A slice per gate change; the owner's approval of each merge is superseded by 0108: the orchestrator merges once gates pass, cross-family judges approve and CI is green, and the gates still run from the trusted copy on the target. One approved exception (decision 0120, DR-049 answer 1A): 0116's gate change lands as one final hand-built bootstrap pull request; after that pull request merges and its changes are synced to the live shared library (@lib/arb), every gate-script change goes through ARB-slice.
