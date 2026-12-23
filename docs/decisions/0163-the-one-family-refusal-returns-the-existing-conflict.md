# 0163: the one-family refusal returns the existing conflict

- **Source:** DR-075, question 3 (answered 3A, 2026-12-22, by the owner)
- **Status:** Accepted
- **Applies to:** 0086; the METHOD-S2 slice

## Decision

The one-family refusal answers with the existing conflict: `409 CONFLICT` on REST and `CONFLICT` on MCP, carrying 0086's message; `arb` exits 5. No new error code is added.
