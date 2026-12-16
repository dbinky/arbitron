# 0098: Test-defect mode is the last gate change built by hand

- **Source:** DR-036, question 4 (answered 4A, 2026-12-15)
- **Status:** Accepted
- **Amended by:** 0120 (DR-049 answer 1A): test-defect mode is not the last hand-built gate change. 0116's gate change lands as one final hand-built bootstrap pull request; after that pull request merges and its changes are synced to the live shared library (@lib/arb), every gate-script change goes through ARB-slice (0096).
- **Applies to:** decision 0066 (ARB-fix test-defect mode)

## Decision

The test-defect mode already built by hand finishes as bootstrap work: one last cross-family review, then its PR. Every later gate change follows decision 0096.

## Consequences

One more exception, written down and closed.
