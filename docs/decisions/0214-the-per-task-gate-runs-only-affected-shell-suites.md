# 0214: the per-task gate runs only the shell suites a change reaches

- **Source:** the owner approved the design on 2026-12-31
- **Status:** Accepted
- **Extends:** [0166](0166-gates-run-less-often.md)

## Decision

In the per-task gate only, run:

- every suite the task changed; and
- every suite that reaches a changed file by naming or sourcing it, directly or through a helper or another script.

It falls back to all suites when unsure: a changed file that cannot be mapped to a suite, or a change to a shared helper, the gate scripts or the mapping itself. The full gate always runs them all. The gate's detail names the suites chosen and why.

## Consequences

Accepted cost: a break outside the selection shows up at the full gate instead of mid-slice, and costs an extra pass. See Part A2 of [the design](../designs/2026-12-31-test-suite-size-and-frequency.md).
