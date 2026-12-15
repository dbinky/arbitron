# 0051: The epic dispatcher commits per target

- **Source:** PR #85 review; the owner's choice among keep and harden, commit per target, or a write-ahead journal (2026-12-09)
- **Status:** Accepted
- **Applies to:** ARB-epic's dispatcher (`epic-cycle.sh` and its state), revising DR-007's commit rule (0022–0028)

## Decision

Each target commits its own state as the cycle reaches it, instead of one commit for the whole cycle. Fences, leftovers, discovery and history are records owned by their target. Streaks are keyed by cycle number. Every external answer (GitHub, the engine) is read through one strict reader.

## Consequences

A crash mid-cycle leaves each target either committed or untouched, so recovery reads per-target records rather than reconstructing a whole cycle. The next steps are a design note revising DR-007's commit rule, its cross-family review, and the rework on #85.
