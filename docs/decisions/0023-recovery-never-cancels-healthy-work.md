# 0023: Recovery never cancels the epic while healthy slices are working

- **Source:** DR-007, question 2 (answered 2A, 2026-12-05)
- **Status:** Accepted
- **Applies to:** ARB-epic recovery

## Decision

Recovery that would cancel the epic run waits until no other slice is running. Healthy work drains first.

## Consequences

Some recoveries take longer.
