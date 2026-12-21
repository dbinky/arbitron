# 0157: reversible requests default after 24 hours

- **Source:** the owner, 2026-12-21, directly ("adopt all four")
- **Status:** Accepted
- **Applies to:** docs/method/decision-requests.md; every decision request opened from now on

## Decision

A decision request marked reversible that has no answer 24 hours after it is published is answered with its recommended options. Its record says "default after 24 hours; the owner may reverse it", and the page is marked answered (default). An irreversible request, or one about money, prod outside promotion or another person, still waits for the owner. An answer the owner gives later replaces the default through a new record.

## Consequences

- Every request page says when its default takes effect.
- Requests already open when this was decided start their 24 hours from this decision.
