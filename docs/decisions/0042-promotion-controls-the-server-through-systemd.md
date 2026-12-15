# 0042: Promotion gets exclusive use through the service manager

- **Source:** DR-009, question 2 (answered 2A, 2026-12-09)
- **Status:** Accepted
- **Applies to:** `promote-prod.sh`

## Decision

Promotion refuses unless the systemd unit is the only launch path and its main process is the only process holding the database and workspace open. It checks before the snapshot and again before any rollback.

## Consequences

The checks live in `promote-prod.sh` only. They are Linux and systemd specific, which matches prod.
