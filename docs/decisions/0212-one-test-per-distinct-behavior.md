# 0212: one test per distinct behavior

- **Source:** the owner approved the design on 2026-12-31
- **Status:** Accepted

## Decision

The testing rule is, word for word:

> Write the failing test first. Write one test per distinct behavior, at the
> cheapest level that can catch its failure. Cover failures and edge cases that
> behave differently; put variations of one behavior in a table. Before adding a
> test, look for an existing one to extend.

It replaces the old rule in `CONTRIBUTING.md` and `AGENTS.md` now; the ARB plan, doer and review prompts change in later work. Test-first development stays. Reviewers may ask for a duplicate test to be merged, as well as for a missing one to be added. Test counts and gate share are recorded monthly in the orchestrator's books.

## Consequences

Accepted cost: reviewers must judge overlap, not just presence. See Part C of [the design](../designs/2026-12-31-test-suite-size-and-frequency.md).
