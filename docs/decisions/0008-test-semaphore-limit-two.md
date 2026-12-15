# 0008: The Go test semaphore starts at two concurrent suites

- **Source:** design §6 and §13 step 5 (the orchestrator sizes the limit from ARB-gate-smoke)
- **Status:** Accepted
- **Applies to:** every ARB gate node (`ARB_TEST_SEM_LIMIT`)

## Context

ARB-gate-smoke ran the build and Go test gates on main, in the gate container, 1, 2 and 4 at once with no limit. The host has 24 hardware threads and 31 GiB of memory, and other projects' runs share it.

| Concurrent | Duration per suite | Throughput | Peak load | Peak gate memory | Outcome |
|---|---|---|---|---|---|
| 1 | 367 s | 367 s per suite | 24 | 1.9 GiB | pass |
| 2 | about 410 s | 205 s per suite | 33 | 3.4 GiB | one run failed on a timing-sensitive test that passes alone |
| 4 | about 590 s | 148 s per suite | 99 | 5.6 GiB | pass, no timeouts |

Memory was not the constraint at this size; load was. At 4 the CPU was oversubscribed about four times. A timing-sensitive test failed under load and the gate correctly reported it as a new failure, which a doer would then chase. The race gate (`go test -race`, several GB per suite) was not exercised.

## Decision

`ARB_TEST_SEM_LIMIT` is 2 on every ARB gate node.

## Consequences

Proven the same day: with three runs at limit 2, the third recorded a 400 s wait in its summary and then passed. Two suites get most of the throughput gain while leaving headroom for race suites and other projects. A third gate waits for a slot; each gate summary records its wait, so contention is visible. The limit is revisited when race suites or the shared "heavy gate" semaphore (§6) give new numbers. The timing-sensitive test is queued for an ARB-fix run.
