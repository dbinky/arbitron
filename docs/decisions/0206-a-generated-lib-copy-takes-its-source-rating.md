# 0206: a generated library copy takes its source's rating

- **Source:** DR-095, answered 1A by the owner on 2026-12-30
- **Status:** Accepted

## Decision

`samples/_lib/arb/` is generated from `scripts/arb/lib/` by `make arb-samples`, and a drift test keeps the two equal. `risk.sh` rates a changed path under `samples/_lib/arb/` at its source's rating in `scripts/arb/lib/` when the same change also changes that source. A copy changed without its source keeps the shared-library rating: risk 3, with the owner's approval.

Every slice that changes a file in `scripts/arb/lib/` lists the matching copy in its scope and runs `make arb-samples` as a step, so the source and the copy land in one pull request.

## Consequences

The `risk.sh` change is built first, as its own slice on main. That slice changes `risk.sh` and its copy, so it is rated risk 3 under the old rule and comes to the owner for approval. After it lands, the gate-script slices in flight (bats test-defect mode, the resume merge, the race limit) get plan revisions that add the copy and the `make arb-samples` step.

## Clarification (orchestrator, 2026-12-30)

A paired copy is reported under its source's area as well as its source's rating, so `risk.sh` gains no new area name in its output. The plan critic for the `risk.sh` slice asked for this to be stated; reusing the source's area is the narrower choice, because it adds nothing to the reporting contract.
