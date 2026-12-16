# 0103: A timing-only test defect is proven by a test that forces the timing

- **Source:** DR-040, question 1 (answered 1A, 2026-12-15, given in the method session and relayed to the books)
- **Status:** Accepted
- **Amends:** decision 0066

## Decision

ARB-fix's test-defect mode accepts a second root-test form. The plan may name a new test, in the bound helper file, that forces the timing the defect depends on (for example, a handler that writes only after the client has exited). It must fail at base every time (20 of 20 under the same check), and at head it and the original flaky test must both pass 20 of 20. The fix may change only that file. The cross-family review judges whether the new test reproduces the stack seen in CI.

## Consequences

slice-check, repro-check and finalize learn the second form, as one ARB-slice (0096) after test-defect mode is live. The arbcli p4Send flake is its first use.
