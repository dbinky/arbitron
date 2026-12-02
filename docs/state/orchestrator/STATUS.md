# ARB orchestrator status

Updated 2026-12-02. Overwritten on every bookkeeping pass.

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
| `@lib/arb` | Merged (#22, #32, #35, #40); installed on prod (private library) |
| ARB profiles, each proven with `ARB-smoke` | Done: all six passed |
| Baseline and gate-semaphore sizing | Done: baseline recorded; limit 2 (decision 0008) |
| Workflows, in the design's order | ARB-fix, ARB-review and ARB-docfix built and smoke-tested; ARB-slice, ARB-epic, ARB-sync, ARB-contract, ARB-canary and ARB-workflow not started |
| Server maintenance hold, `promote-prod.sh`, dev dry run | Not started |

## In flight

No `ARB-*` pipeline runs. See [inflight.md](inflight.md).

## Blocked

- Phase 4 work on remote runners waits on the `ARB-docfix` run that writes DR-002 into the remote-runners docs.

## Decision requests

- DR-001: answered 2026-12-02 (all recommendations); [records 0001–0004](../../decisions/).
- DR-002: answered 2026-12-02 (all recommendations); [records 0005–0007](../../decisions/). The remote-runners spec, design and plans are updated by the first `ARB-docfix` run.
- DR-003: open (keeping judges out of the doer's reach).

## Next 3 actions

1. Run ARB-docfix to write DR-002's outcomes into the remote-runners docs on the epic branch.
2. Build and smoke-test ARB-slice, then the rest of the catalogue in the design's order.
3. Write `promote-prod.sh` with bats tests and dry-run it against dev.
