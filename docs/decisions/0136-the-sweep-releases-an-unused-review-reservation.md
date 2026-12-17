# 0136: the sweep releases an unused review reservation

- **Source:** DR-061, question 1 (answered 1A, 2026-12-17, by the owner)
- **Status:** Accepted
- **Applies to:** arb-admission.sh (the shared admission record)

## Decision

A second automatic release rule: a review reservation is released (spent, with no run) when its slice's run is bound and has ended (completed, failed or cancelled; updatedAt after the review's written_at; no retry_pending) and that run has no ARB-review child in a whole list read. A read error or a truncated list holds it, as the first rule does.

## Consequences

- A slice that ends plan_changes, halted or stopped no longer holds its review's slot until someone releases it by hand.
- A retried slice still gets its review: --restore re-adds a review reservation that was released with no run.
