# 0140: a detail read fails when its parent check fails with a storage error

- **Source:** DR-064, question 1 (answered 1A, 2026-12-17)
- **Status:** Accepted
- **Applies to:** METHOD-A1 (instance get shows a spawned run's parent)

## Decision

When the parent lookup for a detail read (REST instance get, MCP instance_get, arb instance get) fails with a storage error, the read fails: REST answers 500, MCP returns an error, and arb exits non-zero. A missing or unviewable parent still leaves the field out. A successful answer without parentInstanceId therefore always means no parent the caller can see.

## Consequences

- The pause skill stops and reports such a run instead of guessing.
- One more cause of a 500 on the detail route, which its consumers already handle.
