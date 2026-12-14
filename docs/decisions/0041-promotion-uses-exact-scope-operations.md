# 0041: Promotion uses exact-scope operations

- **Source:** DR-009, question 1 (answered 1A, 2026-12-09)
- **Status:** Accepted
- **Applies to:** `promote-prod.sh`; a follow-up server-hold slice

## Decision

A follow-up hold slice adds read, list and delete operations that name the owner and the scope (REST and MCP, admin only, authorised in the service layer), and a list that reports a folder of that name in the other scope, with or without a manifest. Promotion uses only these, so it can show that what it snapshotted, overwrote and would restore is one copy.

## Consequences

One slice (R3, authorisation) lands before `promote-prod.sh`. The operations are additive.
