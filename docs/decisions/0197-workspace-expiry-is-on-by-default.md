# 0197: workspace expiry is on by default

- **Source:** owner, 2026-12-24
- **Status:** Accepted
- **Supersedes:** [0048](0048-failed-workspaces-expire-by-server-setting.md)

## Decision

The engine deletes the workspaces of ended runs, and it does so by default. The limit is 7 days (`workspace.retentiondays`; `0` turns expiry off). Before the first deletion it raises one notification and waits 3 days. A shorter limit, or turning expiry on again, needs a new notice and a new wait.

It covers failed, cancelled and leftover completed runs. A run's whole tree must be over and unchanged for the limit, and paused runs never expire. An expired run can be rerun but not retried.

A workspace directory that matches no run in the database is only logged. It is never deleted, because another server, or this one on a different database, may own it.

The owner chose to build this on a feature branch, not through an ARB run.

## Consequences

A host that upgrades gets the notice without setting anything up. An owner who wants to keep every workspace sets the limit to `0`. The design is [the workspace expiry spec](../superpowers/specs/2026-12-24-workspace-expiry-design.md).
