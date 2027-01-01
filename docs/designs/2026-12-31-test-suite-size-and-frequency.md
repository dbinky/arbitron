# Test suite size and run frequency

> **Replaced in part.** [The plan](../plans/2026-12-31-test-suite-size-and-frequency.md)
> takes Go faults from gremlins directly, not from `samples/harden`, and runs the
> pilot on `tests/arb/epic-plans.bats`, not `gates.bats`.
> [0216](../decisions/0216-test-suite-work-is-built-by-subagents.md) has subagents
> build the work, not the ARB workflows.

- **Status:** Approved by the owner, 2026-12-31
- **Builds on:** decisions 0063, 0120, 0128, 0143, 0166, 0171, 0193 and 0196

## Intent

Testing dominates the time it takes to land a change. Over eight days
(2026-12-23 to 2026-12-31), ARB gate nodes took about 785 of 871 node-hours
(90%). The suite has also more than doubled in Go and grown thirteenfold in
shell since October 1. This design cuts both: how many tests there are, and
how often they run.

## What was measured

Hours are summed across runs that overlap, so they are not elapsed time.

**Frequency**

- An ARB-slice run averages 3.6 gate runs; an ARB-review run averages 2.0.
- 83 commits were gated more than once: 95 extra runs, up to 196 hours. Some of
  those runs covered different checks (per-task against full), so not all of it
  is waste.
- The first gate of each ARB-review run took 105 hours in total.
- About 100 gate hours were spent waiting for a test slot.
- Approximate split of the 607 hours with a saved gate summary: Go race 217,
  bats 212, ordinary Go 157, everything else about 21. Phases are inferred from
  log times and include slot waits.
- The three cuts approved in decision 0166 have merged plans, but no build runs
  were found and `gates.sh` does not contain them.

**Size**

| | 2026-10-01 | 2026-12-31 |
|---|---|---|
| Go test functions | 3,961 | 9,182 |
| bats tests | 272 | 3,585 |

There are about 344,000 lines of Go tests for 122,000 lines of Go code.
`cmd/arbitron` has 81,000 test lines for 4,200 code lines.

Each test in three packages was run alone, and the statement blocks it covers
were recorded:

| Package | Tests | Greedy set keeping the same coverage | Tests with a uniquely covered block |
|---|---|---|---|
| `domain/engine` | 1,482 | 524 | 390 |
| `domain/workflow` | 772 | 260 | 182 |
| `adapter/http` | 655 | 272 | 207 |
| Total | 2,909 | 1,056 | 779 |

This shows overlap, not redundancy: two tests can run the same lines and check
different results. About 300 test bodies in the repository are near-copies of
another in the same package or file.

**Where one CI run's time goes** (124 minutes, green, on `main`)

- The three bats steps took about 67 minutes, one test at a time.
- `cmd/arbitron` ran twice: 15 minutes without a browser, then 35 with one.
- The slowest 200 Go tests were 67% of Go test time. About 7,300 of 10,300
  top-level results took under 0.05 s, so removing fast unit tests saves
  maintenance and review effort, not gate time.

## Goals

1. Each commit gets one full verification, unless its content or base changes.
2. Per-task gates run only what the task can affect.
3. The suite holds one test per distinct behavior, at the cheapest level that
   can catch its failure.
4. The suite stops growing faster than the code.

Proposed targets, measured over a comparable eight days after rollout:

- gate share of ARB node time falls from 90% to 60% or less;
- the bats steps in CI fall from 67 to 30 minutes or less;
- no regression reaches `main` that a removed test would have caught.

## Non-goals and anti-goals

- No numeric quota for deletions. A quota rewards removing the wrong tests.
- No weaker final gate. The full suite, race included, still runs before review
  and publication.
- No change to retry-alone (0063, 0128), race sharding (0171) or slot counts
  (0193).
- Removing tests on coverage alone is a failure of this design, even if every
  gate stays green.

## Approaches considered

1. **Run less often only.** Largest and quickest saving, and no test is lost.
   It leaves the overlap in place, so the cost keeps growing with the suite.
2. **Prune only.** Cuts maintenance and shell-test time. It leaves commits being
   verified repeatedly, and barely moves Go test time.
3. **Run the suites in parallel only.** Shortens one run on an idle host. In a
   sample of bats tests, four of five suites used about 70–110% of one core
   each (the fifth did not finish), so they are CPU work. On a busy host,
   overlapping gates would mostly slow each other down.

**Chosen by the owner:** 1 and 2 side by side, then a capped trial of 3. Less
work helps even when the host is full.

## Part A: run less often

**A1. Build the three approved cuts (0166),** from their merged plans, after
re-checking each plan against today's `gates.sh`:

- `GATES-reuse-identical-commit`: a passing full gate is reused only when head,
  base, gate version and mode all match. This also covers ARB-review's first
  gate, so that needs no separate change.
- `GATES-affected-packages-per-task`: per-task gates test the changed Go packages
  and those that depend on them, without race.
- `GATES-red-runs-named-test`: ARB-fix's red proof runs only the named test.

All three change `gates.sh`, so they land one at a time, in that order.

**A2. Affected shell suites per task.** Today a change under `samples/`,
`scripts/` or `tests/` runs every gate shell suite. In the per-task gate only,
run:

- every suite the task changed; and
- every suite that reaches a changed file by naming or sourcing it, directly or
  through a helper or another script.

If a changed file cannot be mapped to a suite, or a shared helper, the gate
scripts or the mapping itself changed, run them all. The full gate always runs
them all. The gate's detail names the suites chosen and why.

**A3. One `cmd/arbitron` run in CI.** The first Go step leaves out
`cmd/arbitron` and `adapter/renderreview`, which `test-render` runs whole with a
browser. A comparison of both runs' results in a green CI log (decision 0213)
found that every test that passes in the first run also passes in the second,
except five `TestBrowserGate_*` tests, which skip themselves when a browser is
required. Those keep their own line in the first step. `make test` is unchanged.
Accepted cost (0213): apart from those five tests, the first Go step no longer
covers these two packages, so a failure there shows up later in the job.

**Accepted cost (A1 and A2):** a break outside the affected set appears at the
full gate instead of mid-slice, and costs an extra pass.

## Part B: prune

### The rule

A test may be removed, or merged into another, only when both hold:

1. It covers no statement block that the remaining tests leave uncovered. This is
   checked for the whole batch together, because two tests can each look
   removable only while the other stays.
2. The remaining tests catch every planted fault the old suite caught in the code
   under test.

For Go, planted faults come from the mutation scripts in `samples/harden`. For
shell, no mutation tool is in place: the plan lists faults by hand, at least one
for each guard and each exit path the removed tests exercise. A batch whose fault
check cannot complete is not pruned.

**Protected:** tests for security, authorization, credentials, data loss,
migrations, a named past defect, or an approved plan's root test. Removing one
needs the owner's approval by name.

Prefer merging variations into a table-driven test, keeping each case's name and
assertions. When an end-to-end test and a cheaper test catch the same faults,
keep the cheaper one, and keep at least one end-to-end test for each wired path.

### The approval route

It already exists. A pruning slice lists each removed test as an
`ARB-ALLOW delete-test <key>` step in its approved plan, and the tamper gate
rejects any other removal. The plan carries the evidence for both conditions. A
judge from another model family reviews it, as for any slice. Batches built by
subagents under decision 0216 instead list each removal and its evidence in the
batch's record under `docs/evidence/pruning/`; a fresh reviewer reruns the checks,
and a reviewer from another model family checks the pull request.

### Order

Each batch covers one package or suite, small enough to review test by test.

1. **Shell suites,** where count costs the most time: `tests/arb/gates.bats` (345
   tests), then `samples/_lib/tamper-gate_test.bats`,
   `tests/ops/promote-prod.bats` and `tests/arb/epic-cycle.bats`. The gate and
   tamper suites guard the gates themselves, so expect many protected tests.
   `tests/ops` runs only in CI, so pruning it saves nothing in the ARB gates.
2. **`cmd/arbitron`,** starting with the slowest tests. First measure its overlap
   with lower-level tests; it has not been measured.
3. **`domain/engine`, `domain/workflow`, `adapter/http`,** for maintenance rather
   than time.

The first shell batch is a pilot. Report its removals, faults planted and time
saved to the owner before the next batch starts.

## Part C: stop the regrowth

Replace the scenario-category rule with this, in `CONTRIBUTING.md`, `AGENTS.md`
and the ARB plan, doer and review prompts:

> Write the failing test first. Write one test per distinct behavior, at the
> cheapest level that can catch its failure. Cover failures and edge cases that
> behave differently; put variations of one behavior in a table. Before adding a
> test, look for an existing one to extend.

Test-first development stays. Reviewers may ask for a duplicate test to be merged,
as well as for a missing one to be added. Test counts and gate share are recorded
monthly in the orchestrator's books, so growth is visible.

## Part D: trial parallel shell suites

This starts only after A2 and the first shell batches, so the trial measures the
smaller suite.

- Run at most four suites at once, each on its own fresh snapshot with its own
  temporary directory and log.
- Count each extra suite against the shared test slots, so parallel suites do not
  add load beyond today's limit.
- Suites that share a port, a lock or host state stay serial.
- Compare gate times and flaky results over a week with and without it, including
  when several gates overlap. Keep it only if gates finish sooner overall and
  flakes do not rise.

## Sequence

A and B run side by side. C lands early, so new work stops adding overlap. D
comes last. Each item is its own slice through the ARB workflows, except C's prose
and prompt changes, which follow the existing docs and workflow-edit routes. Gate
changes follow 0120. The orchestrator that owns the gates schedules them.

B's batches that edit `tests/arb/gates.bats` must not overlap an open A slice,
which edits the same file.

## Risks

| Risk | Guard |
|---|---|
| Pruning loses real protection | Both conditions, the protected list, per-test approval lines, the pilot |
| The affected mapping misses a suite | Unmapped changes run everything; the full gate always does |
| Reuse accepts a stale pass | Exact match on head, base, gate version and mode, from trusted records only |
| Pruning costs more than it saves | The pilot's report comes before further batches |

## Left to the builder

- How suites are mapped to scripts in A2, within the fallback rules.
- Batch size, and how coverage and fault evidence is stored with a plan.
- How the slot count is taken in part D.

## Decisions this needs

On approval, book: the pruning rule (B), the replacement testing rule (C), and the
single `cmd/arbitron` run in CI (A3). Decision 0166 already covers A1. A2 extends it
to shell suites, so it needs its own record.
