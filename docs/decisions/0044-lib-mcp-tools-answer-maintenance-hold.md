# 0044: The @lib MCP tools answer a held write with MAINTENANCE_HOLD

- **Source:** DR-009, question 4 (answered 4A, 2026-12-09)
- **Status:** Accepted
- **Applies to:** `workflow_write_file` and `workflow_delete_file` for `@lib`

## Decision

The slice of [0041](0041-promotion-uses-exact-scope-operations.md) maps the write fence's error to `MAINTENANCE_HOLD` on the two MCP file tools for `@lib`, as workflow writes and REST already do.

## Consequences

A caller, and promotion, can tell a hold from another failure without reading the message.
