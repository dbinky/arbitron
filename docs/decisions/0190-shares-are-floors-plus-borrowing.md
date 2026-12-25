# 0190: shares are guaranteed floors plus borrowing of idle slots

- **Source:** owner, DR-083 question 2 (A), 2026-12-24
- **Status:** Accepted

## Decision

Floors: this project's method orchestrator 4, this orchestrator 2, the other two projects on the host 4 and 2 (12 of 20). Slots above the floors, and floor slots a project leaves idle, are lent to projects with ready work, in proportion to their ready runs. A project under its floor with ready work gets the next free slots first; a lent slot comes back only when the borrowing run ends. Runs are counted as running, waiting or paused (a parent waiting on its review counts); a slice and its review are admitted together; no run is ever cancelled to meet a share.
