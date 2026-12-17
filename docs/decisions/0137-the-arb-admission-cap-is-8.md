# 0137: the ARB admission cap is 8, four for each orchestrating session

- **Source:** the owner, directly, 2026-12-17
- **Status:** Accepted
- **Applies to:** arb-admission.sh; the orchestrator's and the method session's admission shares

## Decision

At most 8 ARB-* runs are in flight at once, up from 6. The orchestrator keeps 4 and the method session gets 4, up from 2. A review twin counts toward its session's share, as before.

## Consequences

- arb-admission.sh admits up to min(8, --limit).
- Each session's admission helper passes --limit 8 and holds its own share at 4.
- An epic's --max-in-flight share (3 to 6) is unchanged and sits inside the orchestrator's share.
