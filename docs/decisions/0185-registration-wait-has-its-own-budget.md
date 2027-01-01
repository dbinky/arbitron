# 0185: a registration wait has its own budget

- **Source:** owner, DR-081 question 1 (A), 2026-12-24
- **Status:** Accepted
- **Refines:** 0177, 0181

## Decision

A dispatch waiting for runner registration is bounded by its step's configured timeout. Once registration succeeds, the step runs with its full configured timeout, as it would have without the wait, so a step can take up to twice its timeout end to end. Ordinary capacity and slot waiting keep their existing contract.

## Clarification (orchestrator, 2026-12-31)

Time spent before the registration wait (preparing the dispatch, for example the group-resolution turn's preparation) counts against the first budget, together with the registration wait. The first budget therefore covers everything from the step's start until registration succeeds, and it is bounded by the configured timeout. The execution after registration gets the full configured timeout. This keeps the decision's two stated rules together: a step takes at most twice its timeout end to end, and it runs with its full timeout once registered. The plan critic for the group-resolution budget slice asked for this to be stated.
