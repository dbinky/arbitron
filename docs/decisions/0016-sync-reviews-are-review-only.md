# 0016: A sync review only reviews; a separate fixer comes after it

- **Source:** DR-005, question 2 (answered 2A, 2026-12-04, with a note)
- **Status:** Accepted
- **Applies to:** ARB-sync

## Decision

ARB-review runs review-only inside a sync (`max_fix_passes = 0`), so a sync never carries new work. Its findings do not get fixed inside the review.

The owner's note: "A separate toil-based fixer should come after the review." So the findings go to a separate fixer that runs after the review, rather than straight back to the orchestrator as slice rework. The owner then said what "toil-based" means: **mechanical fixes only**. The fixer takes only mechanical findings, such as rebase fallout, renames, lint, imports and test fixtures. Every substantive finding goes back to the orchestrator as slice rework.

## Consequences

- The ARB-sync note gains a mechanical-only fixer stage after the review, outside the review. Its changes are gated, tamper-checked and reviewed again.
- A finding costs a fixer pass and a fresh review, not an in-place fix.
