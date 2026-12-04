# 0015: Every sync gets the full review

- **Source:** DR-005, question 1 (answered 1A, 2026-12-04)
- **Status:** Accepted
- **Applies to:** ARB-sync

## Decision

Every ARB-sync run ends in the full ARB-review panel, including a clean merge, as the parent design already requires. A clean merge adds no change of its own, but the slice now runs against a changed target, and a model reads that interaction before it reaches the epic.

## Consequences

One panel per sync, even for a trivial merge.
