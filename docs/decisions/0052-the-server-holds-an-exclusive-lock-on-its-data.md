# 0052: Every command that opens the database holds an exclusive lock on it

- **Source:** DR-014, question 1 (answered 1A, 2026-12-09)
- **Status:** Accepted
- **Applies to:** the `arbitron` binary (every command that opens the database), `promote-prod.sh`

## Decision

Every `arbitron` command that opens the database takes an exclusive lock file beside it for its whole life, and refuses to start, before any recovery, if the lock is taken. `promote-prod.sh` holds the same lock from the stop to the start, so no second server can open prod's data inside the promotion window.

## Consequences

A second process on the same database (a second server, or a stdio `arbitron mcp`) is refused instead of failing the live server's work; this also closes the arb-cli branch's gap that a second process fails pending interactive turns. One implementation lands on main through an ARB run, and the arb-cli branch adopts it. `promote-prod.sh` may act on prod only once this lock and 0053 have shipped and been promoted.
