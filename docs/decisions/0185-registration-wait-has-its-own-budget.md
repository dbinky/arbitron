# 0185: a registration wait has its own budget

- **Source:** owner, DR-081 question 1 (A), 2026-12-24
- **Status:** Accepted
- **Refines:** 0177, 0181

## Decision

A dispatch waiting for runner registration is bounded by its step's configured timeout. Once registration succeeds, the step runs with its full configured timeout, as it would have without the wait, so a step can take up to twice its timeout end to end. Ordinary capacity and slot waiting keep their existing contract.
