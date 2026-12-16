# ARB orchestrator status

Updated 2026-12-07. Overwritten on every bookkeeping pass.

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
| ARB profiles, each proven with `ARB-smoke` | Done: all six passed; a seventh, ARB-doer-gpt (2026-12-07), passed before its first use in ARB-fix |
| Baseline and gate-semaphore sizing | Done: baseline recorded; limit 2 (decision 0008) |
| Workflows, in the design's order | ARB-fix, ARB-review, ARB-docfix and ARB-slice built and smoke-tested. ARB-epic: design note (#52); scripts merged (#55-#60, #62); dispatcher cycle merged (#66, owner's decision after 12 GPT rounds); 400-attempt cap merged (#73); owner-merge hold merged (#76). The workflow is built on prod (private, not yet smoke-tested). Its route and evidence script changes did not converge in review (16 and 14 GPT rounds); a holistic review (Fable 5.2, checked by Astra 6.2) produced a state model and a rework plan; DR-007 answered. The state model, invariants and exit table (in the design note) were approved by Astra 6.2 after 8 rounds, once automatic adoption of an orphaned launch was cut in favour of fences the orchestrator closes. Its code (fences, one request batch, generation-scoped requests, merge intent ids and `resolve_merge`, a shared state validator) is PR #85: Astra 6.2 rounds 1-7 fixed, round 7 as structural fixes chosen by the owner; round 8's fixes are `500bc7bf` (25 of 26 mutants killed, one equivalent; 1380 tests pass); Astra round 8 found nine more, being fixed (owner's decision). ARB-sync (#71) and ARB-canary (#72) design notes merged as drafts (owner's decision), open findings carried to implementation; DR-005 answered. ARB-contract and ARB-workflow not started |
| Server maintenance hold, `promote-prod.sh`, dev dry run | Hold mapped into three ARB-slice slices. The queue slice merged (#81) and the engine slice merged (#88), each from its ARB-slice run. The write-fence slice's plan was approved by Astra 6.2 after 5 rounds (#91). Its first ARB-slice run stopped at the plan critic (one finding: an unauthorized FIFO test skip), fixed in #93; the slice is dispatched again once that merges. `promote-prod.sh` waits on DR-009 |

## In flight

`ARB-slice` runs: RR-automatic-restart `76422eec` (DeepSeek doer, two-hour limit) and the HOLD-S3 resume `56b25af9` (GLM doer, 0054). See [inflight.md](inflight.md).

## Blocked

- Nothing on the owner. `promote-prod.sh` acts on prod only after the data lock (0052) and the token fence (0053) ship and are promoted; until then it is built, tested and dry-run on dev and refuses prod.

## Decision requests

- DR-001: answered 2026-12-02 (all recommendations); [records 0001–0004](../../decisions/).
- DR-002: answered 2026-12-02 (all recommendations); [records 0005–0007](../../decisions/). The remote-runners spec, design and plans carry them (#47).
- DR-003: answered 2026-12-04 (all recommendations); [records 0013–0014](../../decisions/). Both are engine changes, to be built through ARB runs.
- DR-006: answered 2026-12-09 (1A, 2A, 3C as a copy); [records 0039–0040, 0047](../../decisions/). The copy leaves the original readable by doers, so the dispatcher's unattended merges (`--merges auto`) still wait for the token split (0047). Until then, an attended orchestrator session merges ARB-epic's pull requests in `--merges owner` mode, re-reading each one and merging with its head pinned (0111).
- DR-005: answered 7 × A (records 0015-0021).
- DR-008: answered 2026-12-05 (all recommendations); [records 0029–0032](../../decisions/). The hold's report and write-fence slices and the Vitest reproduce check follow.
- DR-007: answered 2026-12-05 (all recommendations); [records 0022–0028](../../decisions/). The dispatcher rework starts with the design note's model and invariants.
- Owner decisions in session, 2026-12-06: Vitest evidence comes from the run ([0033](../../decisions/0033-vitest-evidence-from-the-run.md)); evidence gates defend against a fallible doer ([0034](../../decisions/0034-evidence-gates-assume-a-fallible-doer.md)).
- DR-010: answered 2026-12-09 (recommendation); [record 0045](../../decisions/0045-startup-backfill-completes-private-registrations-only.md). The HOLD-S3-fence run resumes at task 4.
- DR-011: answered 2026-12-09 (recommendation); [record 0046](../../decisions/0046-newest-execution-of-a-node-is-the-latest.md). ARB-fix runs automatic-restart again, with the one test edit 0046 allows.
- Owner decisions in session, 2026-12-07: fix all of Astra's findings on #85 (rounds 7 and 8) and #82 (rounds 12 and 13, no cap); switch ARB-fix's doer to GPT after three DeepSeek turn failures.
- DR-009: answered 2026-12-09 (all recommendations); [records 0041–0044](../../decisions/). A follow-up hold slice (exact-scope operations, the `@lib` hold code) lands before `promote-prod.sh`.
- DR-012: answered 2026-12-08 (all recommendations); [records 0035–0038](../../decisions/). The Vitest check is rebuilt as one variable on a new branch from main; #82 closes. A throwaway spike tests the design against this repository first.
- DR-013: answered 2026-12-09 (recommendations, delegated); [records 0048–0050](../../decisions/). The engine setting, the clone cleanup script and the per-pass push are built through ARB runs.
- DR-014: answered 2026-12-09 (1A, 2A); [records 0052–0053](../../decisions/). One data-lock implementation lands on main through an ARB run, and the arb-cli branch adopts it.
- Owner decisions in session, 2026-12-09: PR #85 commits per target ([0051](../../decisions/0051-epic-dispatcher-commits-per-target.md)); ARB-slice's doer is GLM after a third DeepSeek failure ([0054](../../decisions/0054-arb-slice-doer-is-glm.md)).
- DR-004: answered 2026-12-04 (all recommendations); [records 0009–0012](../../decisions/). ARB-epic merges nothing unattended until the token split (0009) lands; the 400-attempt cap (0011) is a dispatcher change still to make.

## Next 3 actions

1. The data lock (0052) as a slice through ARB-slice, then the token fence (0053). PR #85: a design note revising DR-007's commit rule for commit per target (0051), its review, and the rework.
2. The Vitest check (0035–0038): design note merged (#119); the owner's build-input decision request, then the rebuild from main and ARB-fix runs for the dashboard flakes.
3. `promote-prod.sh`: design note merged (#120); the `arbdev.sh` evidence prerequisites are in cross-family review; then the script, its bats tests and the dev dry run. The exact-scope hold slice (0041, 0044) after the HOLD-S3 resume.
