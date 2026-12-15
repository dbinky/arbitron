# 0025: A replan's leftovers are accepted and listed in the books

- **Source:** DR-007, question 4 (answered 4A, 2026-12-05)
- **Status:** Accepted
- **Applies to:** ARB-epic replans

## Decision

A replan may leave open the PRs of slices that had settled, and an orphaned reservation lowers capacity until the hourly check reports it. Each replan records the PRs it left open and any held reservations in the epic's status, for the owner to close or release.

## Consequences

Manual tidy-up after a replan, from a list in the books.
