# 0058: Later rescued R3 slices are judged the same way

- **Source:** DR-015, question 2 (answered 2A, 2026-12-10)
- **Status:** Accepted
- **Superseded by:** 0109 (DR-044 question 1, answered 1A, 2026-12-15). The owner holds no judge seat: a pass with exactly one eligible judge family — fresh or rescued — gets that family's review, then stops and the orchestrator raises one decision request; a pass with no eligible family blocks.
- **Amended by:** 0141 (DR-065 question 1, answered 1A): under the current rule (0109), an ARB-fix review over fix_budget promotes the fix to ARB-slice before the one-family stop and raises no decision request for that pass.
- **Applies to:** design §8 (model routing), the orchestrator

## Decision

When a rescue leaves only one eligible family to judge an R3 pass, the run still stops `blocked_no_panel`. The orchestrator gets that family's review and asks the owner to be the second judge, with the diff and the gate results. This is a standing rule; it needs no decision request per slice.

## Consequences

Superseded by 0109: one decision request per pass with exactly one eligible judge family, fresh or rescued alike; a pass with no eligible family blocks, and a pass with a full panel follows ordinary review. The two-family requirement remains the standing rule, and a single judge can be accepted only through the owner's recorded choice for that change. No slice is rerun only to avoid the rescue.
