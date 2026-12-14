# 0064: Main is merged into the epic branch before the remaining regressions

- **Source:** DR-019, question 2 (answered 2A, 2026-12-13)
- **Status:** Accepted
- **Applies to:** the remote-runners epic branch, design §14's Phase 1 order

## Decision

Main is merged into the remote-runners epic branch now, before the remaining branch regressions: conflicts resolved, the full suite run, the baseline re-recorded on Linux. The automatic-restart regression then reruns against the new base. This reorders design §14, which put the regressions first.

## Consequences

The regressions are fixed against the moved base, with main's flake fixes in it. The merge may need fixes of its own. Decision 0059 (epic-branch PRs merge on a local strict check and known failures) lapses once main is in and the baseline is re-recorded.
