# 0091: A bundled sample whose name is taken is skipped and seeds later

- **Source:** DR-034, question 1 (answered 1A, 2026-12-15)
- **Status:** Accepted
- **Applies to:** the boot seeder for bundled samples (METHOD-S4)

## Decision

A bundled sample whose name is already taken, in any scope, is skipped: logged as “skipped: name in use” and not recorded as seeded. If the server's own workflow of that name is later deleted or renamed, the bundled one seeds on the next boot. A fresh install gets the whole bundled set.

## Consequences

A server that runs its own ARB-* workflows keeps them and never sees the bundled copies while its names stand.
