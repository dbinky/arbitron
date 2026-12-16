# 0058: Later rescued R3 slices are judged the same way

- **Source:** DR-015, question 2 (answered 2A, 2026-12-10)
- **Status:** Accepted
- **Applies to:** design §8 (model routing), the orchestrator

## Decision

When a rescue leaves only one eligible family to judge an R3 pass, the run still stops `blocked_no_panel`. The orchestrator gets that family's review and asks the owner to be the second judge, with the diff and the gate results. This is a standing rule; it needs no decision request per slice.

## Consequences

Each rescued R3 slice costs the owner one read. No pass is judged by a weaker panel, and no slice is rerun only to avoid the rescue.
