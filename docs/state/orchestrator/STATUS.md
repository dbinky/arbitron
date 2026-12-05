# ARB orchestrator status

Updated 2026-12-05. Overwritten on every bookkeeping pass.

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
| Workflows, in the design's order | ARB-fix, ARB-review, ARB-docfix and ARB-slice built and smoke-tested. ARB-epic: design note (#52); scripts merged (#55-#60, #62); dispatcher cycle merged (#66, owner's decision after 12 GPT rounds); 400-attempt cap merged (#73); owner-merge hold merged (#76). The workflow is built on prod (private, not yet smoke-tested). Its route and evidence script changes did not converge in review (16 and 14 GPT rounds); a holistic review (Fable 5.2, checked by Astra 6.2) produced a state model and a rework plan, which waits on DR-007. ARB-sync (#71) and ARB-canary (#72) design notes merged as drafts (owner's decision), open findings carried to implementation; DR-005 open. ARB-contract and ARB-workflow not started |
| Server maintenance hold, `promote-prod.sh`, dev dry run | Hold mapped into three ARB-slice slices; the queue slice is planned, the other two wait on DR-008. `promote-prod.sh` not started |

## In flight

No `ARB-*` pipeline runs. See [inflight.md](inflight.md).

## Blocked

- The ARB-epic dispatcher rework, and so its smoke test, waits on DR-007. The DR-002 docs were merged into the epic branch (#47). That branch's CI is red on its own known regressions, which are the first item of Phase 1.

## Decision requests

- DR-001: answered 2026-12-02 (all recommendations); [records 0001–0004](../../decisions/).
- DR-002: answered 2026-12-02 (all recommendations); [records 0005–0007](../../decisions/). The remote-runners spec, design and plans carry them (#47).
- DR-003: answered 2026-12-04 (all recommendations); [records 0013–0014](../../decisions/). Both are engine changes, to be built through ARB runs.
- DR-006: open (the doer token split under 0009). Until it is answered, every ARB-epic merge waits for the owner.
- DR-005: answered 7 × A (records 0015-0021).
- DR-008: open (three server-hold contracts, and how ARB-fix reproduces a dashboard bug). The hold's queue slice has no open gap; its other two slices and the dashboard flake fixes wait on it.
- DR-007: open (how the epic dispatcher recovers from crashes and replans; seven questions). The dispatcher rework waits on it.
- DR-004: answered 2026-12-04 (all recommendations); [records 0009–0012](../../decisions/). ARB-epic merges nothing unattended until the token split (0009) lands; the 400-attempt cap (0011) is a dispatcher change still to make.

## Next 3 actions

1. Owner: answer DR-007. Then the dispatcher rework: the state model, invariants and exit table in the design note, a shared state validator and table-driven crash tests, then the coupling removed; judged against those invariants.
2. The ARB-epic two-slice smoke, then the doer token split (decision 0009, DR-006); then implement ARB-sync and ARB-canary (DR-005 answered), each open finding a required test.
3. An `ARB-fix` run for the recurring GraphView test flake (it failed #62, #66 and #73 once each); then ARB-contract, the server hold, and `promote-prod.sh`.
