# 0021: A canary pass is a regression check

- **Source:** DR-005, question 7 (answered 7A, 2026-12-04)
- **Status:** Accepted
- **Applies to:** ARB-canary's evidence

## Decision

A pass shows the build behaved correctly through its REST interface in the tested scenarios. The code is reviewed before it merges, so the canary guards against regressions, not against a deliberately deceptive binary.

## Consequences

A deceptive binary is out of scope for the canary.
