# 0216: the test suite work is built by subagents instead of ARB runs

- **Source:** the owner, in session, 2026-12-31
- **Status:** Accepted

## Decision

The work in [the design](../designs/2026-12-31-test-suite-size-and-frequency.md) is built by subagents instead of ARB runs. This is a one-time exception to [0096](0096-gate-script-changes-are-slices.md) and [0120](0120-0116-lands-as-one-bootstrap-pr-with-bats-root-tests.md) for its gate changes.

The exception covers only this design's plan. Every pull request still needs green CI and a review by a model family other than its author's.

## Consequences

Accepted cost: these changes do not pass through the ARB gates while being built.
