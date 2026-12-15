# 0085: Bundled ARB-* samples name role aliases

- **Source:** DR-031, question 1 (answered 1A, 2026-12-15)
- **Status:** Accepted
- **Applies to:** samples/ARB-*; the default profile list; the alias-to-role table

## Decision

Sample nodes name roles from the default list (coder, reviewer, rescue, planner, and a new second-family judge role). A generated table maps each live ARB-* profile to its role, so the live copies keep their profiles.

## Consequences

A fresh install runs the samples on its default profiles; the books’ live copies are unchanged.
