# 0030: The drain's quiet signal is no walkers and no state change for 10 seconds

- **Source:** DR-008, question 2 (answered 2A, 2026-12-05)
- **Status:** Accepted
- **Applies to:** the server hold report; promotion's drain

## Decision

The hold report lists active walkers and the time of the last instance state change. The drain needs no walkers and no state change for 10 seconds.

## Consequences

No in-flight write counter is added.
