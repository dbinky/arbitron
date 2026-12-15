# 0011: One ARB-epic instance is capped at 400 attempts

- **Source:** DR-004, question 3 (answered 3A, 2026-12-04)
- **Status:** Accepted
- **Applies to:** ARB-epic's dispatcher; the admission record

## Context

Admission binds a reservation to its run by reading one page of 500 children of the spawning instance. The dispatcher pages to the end, but admission does not, so a reservation that first needs binding past 500 children could stay held and use up capacity.

## Decision

The dispatcher stops starting once its instance has 400 children, ending the cycle `stuck spawner_full`. The orchestrator then ends that ARB-epic instance and starts a successor, which adopts the children as the design already allows.

## Consequences

- A small dispatcher change with a test, and a rare orchestration step.
