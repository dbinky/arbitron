# ARB orchestrator status

Updated 2026-12-06. Overwritten on every bookkeeping pass.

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
| Workflows, in the design's order | ARB-fix, ARB-review, ARB-docfix and ARB-slice built and smoke-tested. ARB-epic: design note (#52); scripts merged (#55-#60, #62); dispatcher cycle merged (#66, owner's decision after 12 GPT rounds); 400-attempt cap merged (#73); owner-merge hold merged (#76). The workflow is built on prod (private, not yet smoke-tested). Its route and evidence script changes did not converge in review (16 and 14 GPT rounds); a holistic review (Fable 5.2, checked by Astra 6.2) produced a state model and a rework plan; DR-007 answered. The state model, invariants and exit table (in the design note) were approved by Astra 6.2 after 8 rounds, once automatic adoption of an orphaned launch was cut in favour of fences the orchestrator closes. Its code (fences, one request batch, generation-scoped requests, merge intent ids and `resolve_merge`, a shared state validator) is PR #85: Astra 6.2 rounds 1-4 fixed (round 4's findings in `3efb1b26`; 21 mutants, all killed; 1335 tests pass). Round 5 asked for ten more changes, three of them in round 4's own fixes; held for the owner (a failure repeated after a fix). ARB-sync (#71) and ARB-canary (#72) design notes merged as drafts (owner's decision), open findings carried to implementation; DR-005 answered. ARB-contract and ARB-workflow not started |
| Server maintenance hold, `promote-prod.sh`, dev dry run | Hold mapped into three ARB-slice slices. The queue slice merged (#81) and the engine slice merged (#88), each from its ARB-slice run. The write-fence slice's plan was approved by Astra 6.2 after 5 rounds (#91). Its first ARB-slice run stopped at the plan critic (one finding: an unauthorized FIFO test skip), fixed in #93; the slice is dispatched again once that merges. `promote-prod.sh` waits on DR-009 |

## In flight

No `ARB-*` runs. See [inflight.md](inflight.md).

## Blocked

- The owner: DR-009 (promotion); PR #82 after Astra's round 10 (a full round 11, narrowing it to fail-closed with the remaining risks recorded, or parking it); PR #85 round 6 (fix all ten, recommended). The ARB-epic smoke waits on the dispatcher rework. The DR-002 docs were merged into the epic branch (#47). That branch's CI is red on its own known regressions, which are the first item of Phase 1.

## Decision requests

- DR-001: answered 2026-12-02 (all recommendations); [records 0001–0004](../../decisions/).
- DR-002: answered 2026-12-02 (all recommendations); [records 0005–0007](../../decisions/). The remote-runners spec, design and plans carry them (#47).
- DR-003: answered 2026-12-04 (all recommendations); [records 0013–0014](../../decisions/). Both are engine changes, to be built through ARB runs.
- DR-006: open (the doer token split under 0009). Until it is answered, every ARB-epic merge waits for the owner.
- DR-005: answered 7 × A (records 0015-0021).
- DR-008: answered 2026-12-05 (all recommendations); [records 0029–0032](../../decisions/). The hold's report and write-fence slices and the Vitest reproduce check follow.
- DR-007: answered 2026-12-05 (all recommendations); [records 0022–0028](../../decisions/). The dispatcher rework starts with the design note's model and invariants.
- Owner decisions in session, 2026-12-06: Vitest evidence comes from the run ([0033](../../decisions/0033-vitest-evidence-from-the-run.md)); evidence gates defend against a fallible doer ([0034](../../decisions/0034-evidence-gates-assume-a-fallible-doer.md)).
- DR-009: open (2026-12-06), from the write-fence plan review: exact-scope operations, exclusive use during promotion, changes with no byte-exact inverse, and the hold code on the `@lib` tools. Blocks `promote-prod.sh`.
- DR-004: answered 2026-12-04 (all recommendations); [records 0009–0012](../../decisions/). ARB-epic merges nothing unattended until the token split (0009) lands; the 400-attempt cap (0011) is a dispatcher change still to make.

## Next 3 actions

1. The write-fence slice: merge #93, dispatch ARB-slice again; then, with DR-009 answered, `promote-prod.sh` and its dev dry run.
2. The dispatcher rework (PR #85): round 6 once the owner says go, then merge and the ARB-epic smoke.
3. The Vitest reproduce check (PR #82): the owner's choice after round 10; then ARB-fix runs for the three dashboard flakes.
