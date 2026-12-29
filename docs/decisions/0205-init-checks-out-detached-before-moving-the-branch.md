# 0205: init checks the merge out detached before it moves the branch

- **Source:** DR-094, answered 1B by the owner on 2026-12-29
- **Status:** Accepted

## Decision

Record 0204's resume merge publishes in this order:

1. Check the merge commit out detached into the clean work tree. If git refuses, nothing has moved.
2. Move the branch to the merge commit with `git update-ref`, giving the old head as the expected value.
3. Reattach HEAD to the branch. The tree is the same, so no files change.

On every run, before doing anything else, init halts with a decision request if HEAD is detached or the work tree is not clean. An interrupted publication therefore always leaves a state that the next run catches, and init keeps no record of its own.

## Consequences

The record 0204 plan revision is written with this order. The planner's alternative, a per-run record kept outside the work tree, is not built.
