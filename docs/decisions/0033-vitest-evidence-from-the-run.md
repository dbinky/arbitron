# 0033: Vitest evidence comes from the run, not from the test source

- **Source:** the owner, in session (2026-12-06), after eight review rounds on the Vitest reproduce check (#82)
- **Status:** Accepted
- **Applies to:** ARB-fix's red and kept checks and the wiring gate for dashboard (Vitest) roots

## Decision

Static reasoning about Vitest test source stops being the proof. Each review round of it found a new way a case could earn red without running its body, or wiring could pass without the entry point running. The evidence now comes from what the run itself shows:

- **Every case is joined.** A case counts only when it joins exactly one record from the gates' trusted reporter, with the same state.
- **Failures come from the body.** A failure counts only when it happened inside the case's own test callback.
- **Wiring runs the entry.** Wiring needs the planned entry declaration to run during a passing case of the root. That run must succeed.
- **Expected inputs stay frozen.** The inputs a reproduction compares against cannot change beside the fix.

## Consequences

The gates add a trusted Vitest config wrapper, setup file and reporter to the snapshot of each dashboard run, and rerun a wiring root alone. Plans with a Vitest root name their `entry_module`.
