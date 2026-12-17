# 0139: ARB-review refuses a spent admission slot when it starts

- **Source:** DR-063, question 1 (answered 1A, 2026-12-17)
- **Status:** Accepted
- **Applies to:** 0136; arb-admission.sh; ARB-review

## Decision

ARB-review's first node runs an admission start check: its token must be held and not spent, and its parent run must match. Otherwise the review ends at once, before any model call, as stopped. The sweep's release of an unused review reservation (0136) keeps only its own checks (the slice run ended completed or failed, no review child, a short wait) and no longer claims that a late review is impossible: a late review fails closed instead.

## Consequences

- arb-admission.sh gains a start-check mode, with bats tests and its own cross-family review.
- 0136's safety argument against a late-starting review is withdrawn; its release rule stays as built.
