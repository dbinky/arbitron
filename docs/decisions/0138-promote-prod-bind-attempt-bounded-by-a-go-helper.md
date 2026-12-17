# 0138: a small Go helper bounds promote-prod's bind attempt

- **Source:** DR-062, question 1 (answered 1A, 2026-12-17)
- **Status:** Accepted
- **Applies to:** 0135; promote-prod.sh Task 15

## Decision

A small Go program in this repository, with go tests, replaces the shell's `wait_bound`. It starts each bind attempt in its own process group with signals held until the group id is known, has the kernel kill the attempt if the helper itself dies (parent-death signal), times the deadline on the monotonic clock, does not pass the lock descriptor to the attempt, and ends the group with one kill. promote-prod.sh builds it from the same reviewed tree, or takes it from the build being promoted. The rest of Task 15 stays in shell.

## Consequences

- The bar of 0135 is met by the helper, not by more shell rounds.
- promote-prod's bats tests drive the helper rather than the shell functions it replaces.
- The work sits on the promotion's critical path (about a day to build and review).
