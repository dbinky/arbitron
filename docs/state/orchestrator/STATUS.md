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
- DR-003: answered 2026-12-04 (all recommendations); [records 0013–0014](../../decisions/). Both are engine changes, to be built through ARB runs.
- DR-004: answered 2026-12-04 (all recommendations); [records 0009–0012](../../decisions/). ARB-epic merges nothing unattended until the token split (0009) lands; the 400-attempt cap (0011) is a dispatcher change still to make.

## Next 3 actions

1. Merge #66 as is (owner, 2026-12-04); the 400-attempt cap and the doer token split (DR-004) and the DR-003 engine changes.
2. Write `promote-prod.sh` with bats tests and dry-run it against dev (independent of #66).
3. After #66: the ARB-epic workflow and its two-slice smoke; then ARB-sync, ARB-contract, ARB-canary and ARB-workflow.
