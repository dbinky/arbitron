# ARB orchestrator status

Updated 2026-12-04. Overwritten on every bookkeeping pass.

## Epics

| Epic | Phase | State |
|---|---|---|
| remote-runners | Phase 0, bootstrap (design §13) | In progress; the epic itself starts after bootstrap |

## Bootstrap (design §13)

| Step | State |
|---|---|
| Redaction check for the books | Merged (#19, #25) |
| Dev CI artifact, pull-and-deploy timer | Merged (#21); live |
| First canary set | Merged (#20); runs on dev |
| `@lib/arb` | Merged (#22, #32, #35, #40, #48); installed on prod (private library) |
| ARB profiles, each proven with `ARB-smoke` | Done: all six passed |
| Baseline and gate-semaphore sizing | Done: baseline recorded; limit 2 (decision 0008) |
| Workflows, in the design's order | ARB-fix, ARB-review, ARB-docfix and ARB-slice built and smoke-tested (ARB-slice smoke: approved end to end, scratch PR #50). ARB-epic: design note (#52); scripts merged: start check (#55), plan check (#56), approval record (#57), plans publish (#58), trusted engine reads (#59), admission record (#60); the redaction notice it merges on (#62). Dispatcher cycle mode is #66, awaiting the owner after 12 GPT rounds; the workflow itself follows. ARB-sync, ARB-contract, ARB-canary and ARB-workflow not started |
| Server maintenance hold, `promote-prod.sh`, dev dry run | Not started |

## In flight

No `ARB-*` pipeline runs. See [inflight.md](inflight.md).

## Blocked

- Nothing. The DR-002 docs were merged into the epic branch (#47). That branch's CI is red on its own known regressions, which are the first item of Phase 1.

## Decision requests

- DR-001: answered 2026-12-02 (all recommendations); [records 0001–0004](../../decisions/).
- DR-002: answered 2026-12-02 (all recommendations); [records 0005–0007](../../decisions/). The remote-runners spec, design and plans carry them (#47).
- DR-003: open (keeping judges out of the doer's reach).
- DR-004: open (what the dispatcher may assume at merge time; four questions). Until it is answered, ARB-epic merges nothing unattended.

## Next 3 actions

1. Owner: decide #66 (merge as is, fix round 12, or split out auto-merge); answer DR-003 and DR-004.
2. Write `promote-prod.sh` with bats tests and dry-run it against dev (independent of #66).
3. After #66: the ARB-epic workflow and its two-slice smoke; then ARB-sync, ARB-contract, ARB-canary and ARB-workflow.
