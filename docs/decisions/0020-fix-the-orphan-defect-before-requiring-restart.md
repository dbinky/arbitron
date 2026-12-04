# 0020: The orphan defect is fixed before the restart scenario is required

- **Source:** DR-005, question 6 (answered 6A, 2026-12-04)
- **Status:** Accepted
- **Applies to:** ARB-canary's policy; the defect recorded with decision 0003

## Decision

An `ARB-fix` run fixes the defect where script children outlive a server-only crash and can repeat a step after a retry. Then the policy requires `restart` for every caller. Until then `restart` is an authorized skip, recorded.

## Consequences

Restart regressions go unchecked in ARB-canary until the fix lands.
