# ARB orchestrator status

Updated 2026-12-02. Overwritten on every bookkeeping pass.

## Epics

| Epic | Phase | State |
|---|---|---|
| remote-runners | Phase 0, bootstrap (design §13) | In progress; the epic itself starts after bootstrap and DR-002 |

## Bootstrap (design §13)

| Step | State |
|---|---|
| Redaction check for the books | Merged (#19) |
| Dev CI artifact, pull-and-deploy timer | In review (#21; merges after #20) |
| First canary set | In review (#20) |
| `@lib/arb` | In review (#22) |
| ARB profiles, each proven with `ARB-smoke` | Done: all six passed |
| Baseline and gate-semaphore sizing | Next, after #22 |
| Workflows, in the design's order | Not started |
| Server maintenance hold, `promote-prod.sh`, dev dry run | Not started |

## In flight

No `ARB-*` pipeline runs. See [inflight.md](inflight.md).

## Blocked

- Phase 4 work on remote runners waits on DR-002.

## Open decision requests

- [DR-001](../../decision-requests/DR-001.html): promotion safety and where branch code runs. Work proceeds on the recommendations, which are reversible.
- [DR-002](../../decision-requests/DR-002.html): remote runners, three Phase 4 gaps.

## Next 3 actions

1. Land #20, #21 and #22 after their cross-family reviews.
2. Install the dev pull timer and confirm the first automatic deploy.
3. Run `ARB-baseline` on `main`, then size the gate semaphore.
