# 0017: An unused review reservation is released only with proof

- **Source:** DR-005, question 3 (answered 3A, 2026-12-04)
- **Status:** Accepted
- **Applies to:** ARB-sync, ARB-epic's dispatcher, the admission record

## Decision

The dispatcher may release a sync's unused review reservation only when every one of these holds:

- the sync instance is terminal;
- the server reports no walker for it (the maintenance hold's drain signal);
- its trace shows the review spawn never ran;
- no run carries the review's launch token;
- admission's generation check shows no restore in between.

A retry must restore admission before it can reach the spawn. Until the server reports walkers, such a reservation stays held.

## Consequences

A small admission and dispatcher change. Reservations are held, and released by hand, until the walker signal exists.
