# 0156: R1 and R2 fixes skip the plan

- **Source:** the owner, 2026-12-21, directly ("adopt all four")
- **Status:** Accepted
- **Applies to:** dispatch; ARB-fix; docs/method/rules.md and cycle.md

## Decision

A bug fix whose scope is R1 or R2 goes straight to ARB-fix: a reproducing test, the fix, the gates and a review from another family. It gets no written slice plan. Only R3 work, and work with more than one task, gets a slice plan.

## Consequences

- ARB-fix already works this way. A fix that grows past its fix budget is promoted to ARB-slice (decision 0141), and from then on it gets a plan.
