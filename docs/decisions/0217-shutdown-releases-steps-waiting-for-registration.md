# 0217: shutdown releases steps still waiting for their first registration

- **Source:** DR-096, answered 1A by the owner on 2027-01-01
- **Status:** Accepted
- **Refines:** 0185

## Decision

At shutdown, a step that is still waiting for this boot's first runner registration is released. The wait ends, no attempt is recorded, no workflow retry is spent, and no failure is recorded for the step. The run stays in its running state, so on the next boot crash recovery resumes it exactly as it would after a crash. Steps that are already executing keep the existing graceful drain.

## Consequences

Before the engine waits for its walkers to finish at shutdown, it first ends any registration waits. A shutdown during a registration outage, or a server that fails to bind before it is ready, no longer hangs. The fix is built as one slice on the startup slice's re-land branch, so it is reviewed together with that slice before both merge into the epic.
