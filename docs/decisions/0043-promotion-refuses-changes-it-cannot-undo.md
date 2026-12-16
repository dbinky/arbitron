# 0043: Promotion refuses a change it cannot undo byte for byte

- **Source:** DR-009, question 3 (answered 3A, 2026-12-09)
- **Status:** Accepted
- **Applies to:** `promote-prod.sh`

## Decision

`promote-prod.sh` fails closed, naming the file, on any change with no exact inverse today: a supporting file added to a workflow that exists only in the shared scope, and an overwrite or delete of a file MCP cannot carry byte for byte (invalid UTF-8) or that is over the 10 MiB write limit. The inverses are built only when a change set needs one.

## Consequences

A rare change set waits for a slice that adds a byte-preserving read and restore.
