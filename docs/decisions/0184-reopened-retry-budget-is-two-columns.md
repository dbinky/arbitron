# 0184: a reopened retry budget is two columns on the progress table

- **Source:** owner, DR-080 question 2 (A), 2026-12-24
- **Status:** Accepted

## Decision

A new migration adds `budget` (attempts allowed; NULL means the manifest's retry count, as today) and `reopened` (manual reopens, default 0) to `node_retry_progress`. A manual retry clears `exhausted`, raises `budget` by the node's retry count and counts attempts forward. Existing rows read as never reopened. The down migration drops both columns.
