# 0016: A sync review only reviews; a separate fixer comes after it

- **Source:** DR-005, question 2 (answered 2A, 2026-12-04, with a note)
- **Status:** Accepted
- **Applies to:** ARB-sync

## Decision

ARB-review runs review-only inside a sync (`max_fix_passes = 0`), so a sync never carries new work. Its findings do not get fixed inside the review.

The owner's note: "A separate toil-based fixer should come after the review." So the findings go to a separate fixer that runs after the review, rather than straight back to the orchestrator as slice rework. What "toil-based" means for that fixer's shape is to be confirmed with the owner before the fixer is designed.

## Consequences

- The ARB-sync note gains a fixer stage after the review, outside the review, whose design waits on the owner's confirmation.
- A finding costs a fixer pass and a fresh review, not an in-place fix.
