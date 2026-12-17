# 0135: the promote-prod bind deadline is judged by a fail-closed bar

- **Source:** DR-060, question 1 (answered 1A, 2026-12-17, by the owner)
- **Status:** Accepted
- **Applies to:** promote-prod.sh Task 15 (the swap, the checks after it, the rollback)

## Decision

Each bind attempt runs in its own process group and is ended by one signal to the group, replacing the process-tree walk. The deadline is done when a late binding is refused, no process of the attempt survives it or keeps holding the lock, and the overrun is bounded by the remaining budget plus a stated grace, with a test. One more cross-family review round confirms that. A smaller timing overrun found after that is recorded in the task's residuals, not reworked.

## Consequences

- Task 15 gets one more fix round (process-group bound, setup and cleanup grace) and one confirming review.
- The unverified window after a swap can run a little past its deadline, by the stated grace, before the unit is stopped.
