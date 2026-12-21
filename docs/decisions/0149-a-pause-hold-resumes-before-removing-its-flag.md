# 0149: a session's own hold resumes its pauses before removing its flag

- **Source:** DR-070, question 1 (answered 1A, 2026-12-21, by the owner)
- **Status:** Accepted
- **Applies to:** 0134; docs/method/shared-server.md (the maintenance hold); the METHOD-P7 pause skill

## Decision

A session's own hold resumes the runs it paused, each with its hold key, while its flag still stands, then removes the flag and tells the other sessions, as a promotion does.

## Consequences

- No other hold can begin between the resume and the flag's removal.
- shared-server.md's two sentences on the flag-holder exception and the own-hold ending order change in the METHOD-P7 plan's doc-fix.
