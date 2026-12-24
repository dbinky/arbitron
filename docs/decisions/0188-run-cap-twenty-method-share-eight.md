# 0188: the run cap is 20; the method orchestrator's share is 8

- **Source:** owner, 2026-12-24
- **Status:** Accepted
- **Supersedes:** 0180

## Decision

The server's global and per-user run caps go from 16 to 20. The four extra slots go to this project's method orchestrator, whose share becomes 8; the other shares are unchanged (this orchestrator 4, the other two projects on the host 6 and 2). ARB's total is 12. Shares count runs that are running, waiting or paused, with a parent waiting on its review counting; a lower share only stops new admissions.

## Consequences

The orchestrators' measured demand (2026-12-24) was about 19 ready runs, rising to about 30, and all four named test-gate capacity, not the run cap, as their bottleneck. ARB's five test-gate slots are unchanged, so extra ARB runs queue at the gate. DR-083 proposes a shared allocation file in place of fixed shares.
