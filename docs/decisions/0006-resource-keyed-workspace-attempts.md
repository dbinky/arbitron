# 0006: Workspace attempts are keyed by the step's resource

- **Source:** DR-002, question 2 (answered 2A, 2026-12-02)
- **Status:** Accepted
- **Applies to:** remote runners, Phase 4 Tasks 11 and 12

## Context

Merge resolutions must be able to move between runners, but workspace sync keyed every attempt to the parent run. A resolution needs its own key, checkpoint storage and transfer scope.

## Decision

The existing sync path is generalised: when a step carries a resource (such as a resolution), its attempt claim, checkpoint storage and transfer token are keyed to that resource; otherwise to the run, as before. The job key keeps the parent run. Stream operations may use a workspace when a resource descriptor is present. There is one move path.

## Consequences

- Medium to high effort in the Phase 3 sync path; the Phase 3 tests must pass again.
- Task 12's transfer-token scope follows from this rule.
