# 0215: a capped trial of parallel shell suites, in ARB gates only

- **Source:** the owner approved the design on 2026-12-31
- **Status:** Accepted

## Decision

The trial starts after the per-task suite selection (0214) and the first shell pruning batches, so it measures the smaller suite. It applies to ARB gates only.

- At most four suites run at once, each on its own fresh snapshot with its own temporary directory and log.
- Each extra suite counts against the shared test slots, so load stays within today's limit.
- Suites that share a port, a lock or host state stay serial.

Gate times and flaky results are compared over a week with and without it, including when several gates overlap. It is kept only if gates finish sooner overall and flakes do not rise. Otherwise it is reverted.

## Consequences

Accepted cost: a week of measurement, and extra load during the trial. See Part D of [the design](../designs/2026-12-31-test-suite-size-and-frequency.md).
