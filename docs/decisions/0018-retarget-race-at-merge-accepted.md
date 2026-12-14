# 0018: The retarget race at merge is accepted

- **Source:** DR-005, question 4 (answered 4A, 2026-12-04)
- **Status:** Accepted
- **Applies to:** ARB-epic's merges, including synced heads

## Decision

GitHub's merge call pins the head, not the base. Under decision 0009 only the owner and the dispatcher can retarget a pull request, and the owner does not retarget open ARB pull requests. The `foreign_merge` detection stays the backstop.

## Consequences

A retarget inside the window would land once before the epic stops.
