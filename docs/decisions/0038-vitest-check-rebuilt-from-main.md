# 0038: The Vitest check is rebuilt on a new branch from main

- **Source:** DR-012, question 4 (answered 4A, 2026-12-08)
- **Status:** Accepted
- **Applies to:** PR #82 and its replacement

## Decision

The check is rebuilt on a new branch from `main`. It carries over #82's reusable pieces: the snapshot runner, the reporter's case join, the forced `tsc` and the reserved names. #82 is closed with a pointer to the new branch, and its branch is kept for the record.

## Consequences

The new branch is reviewed as new code against 0035–0037, not as deletions from 16 rounds of patches.
