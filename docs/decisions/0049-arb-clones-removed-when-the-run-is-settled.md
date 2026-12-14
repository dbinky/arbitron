# 0049: ARB's per-run clone is removed once the run and its pull request are settled

- **Source:** DR-013, question 2 (answered 2B, 2026-12-09, delegated by the owner)
- **Status:** Accepted
- **Applies to:** ARB's trusted per-run clones; the evidence directory is unaffected

## Decision

A trusted script removes a run's clone once the run is terminal and its pull request has merged or closed, or the run produced none. Evidence is kept.

## Consequences

A small script with bats tests, run from the dispatcher's cycle or a timer. Re-gating an old run needs a fresh clone.
