# 0063: The test gate re-runs a new failure in isolation

- **Source:** DR-019, question 1 (answered 1A, 2026-12-13)
- **Status:** Accepted
- **Applies to:** the `go-tests` and `race` gates (`@lib/arb` gates)

## Decision

When a test fails that passed in the baseline, the gate re-runs it three times on its own, in the same container. It counts the test as a new failure only if it fails all three times; otherwise it records the test as flaky in the gate's evidence. A package that does not finish still fails the gate. The gate stays a script: a model neither runs nor waives these re-runs.

## Consequences

A suite whose failures rotate can pass, and the flaky tests are on record for their own fixes. A test that fails only rarely can slip through. Gate runs take longer when tests fail. The change goes through its own reviewed PR with bats tests.
