# 0150: an exhausted review pushes its fix rounds to a side branch

- **Source:** DR-071, question 1 (answered 1A, 2026-12-21, by the owner)
- **Status:** Accepted
- **Applies to:** ARB-review (end-rounds, end-pass-cap)

## Decision

When ARB-review stops because its rounds or its pass cap are used up, it pushes the fixer's commits to the side branch `<pr branch>-review-wip-<run id prefix>` after the same redaction check finalize-pr runs, and names it in the run's output. The PR head is never moved by it. A later review may start from the side branch; its gates and review run in full.

## Consequences

- A single-judge R3 approval already pushes to `<pr branch>-single-judge-<run id prefix>` under 0109; this extends the same rule to exhausted reviews.
- Side branches are deleted when their PR merges or closes.
