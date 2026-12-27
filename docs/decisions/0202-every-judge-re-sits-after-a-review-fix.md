# 0202: every judge re-sits on the new head after a review fix

- **Source:** DR-090, answered 1A by the owner on 2026-12-27
- **Status:** Accepted

## Decision

When an ARB-review fixer changes the code, the next round seats the whole panel again on the new head, not only the judge that asked for the change. An approval counts only for the commit it judged, so every risk-3 merge carries two approvals of the exact commit that merges.

## Consequences

A changed round costs one more judge pass. Until ARB-review is changed, a review that ends with one judge's approval of an earlier head gets a fresh ARB-review of the final head before it merges; the first such case was a method-session PR in its A6 slice.
