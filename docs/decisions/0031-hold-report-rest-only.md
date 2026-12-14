# 0031: The hold report is REST-only for now

- **Source:** DR-008, question 3 (answered 3A, 2026-12-05)
- **Status:** Accepted
- **Applies to:** the server hold report

## Decision

GET /api/v1/system/hold, admin only. An MCP tool can follow later.

## Consequences

No wire-contract approval needed for the hold slices.
