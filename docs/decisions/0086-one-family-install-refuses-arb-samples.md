# 0086: A one-family install refuses an ARB-* sample at start

- **Source:** DR-031, question 2 (answered 2A, 2026-12-15)
- **Status:** Accepted
- **Applies to:** the profile-readiness check (METHOD-S2); every ARB-* sample

## Decision

A run of an ARB-* sample on an install with one model family is refused before it starts: “needs a judge from a second family; add a connection for one”. Nothing ever judges with its own family.

## Consequences

A one-family install cannot run ARB-* samples until it adds a second family.
