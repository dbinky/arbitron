# 0166: gates run less often

- **Source:** the owner, 2026-12-22, approved in the method session ("yes, pass the three gate changes to arbitron-orch") and confirmed in the orchestrator's session ("yes, book the gate-frequency changes")
- **Status:** Accepted
- **Applies to:** `scripts/arb/lib/gates.sh`; ARB-slice, ARB-fix and ARB-review gate nodes

## Decision

Three changes cut how often the gate suite runs. Since 2026-12-08, ARB runs spent about five times longer in gate nodes than in model nodes. Each change is a gate-script slice (0096) with bats tests, mutation checks on its new guards, and a review from another family.

1. **Reuse for an identical commit.** A re-gate whose head commit, base commit, gate-script version and gate mode all exactly match a trusted passing evidence record returns that record instead of running again. Any mismatch, unreadable record or non-passing verdict means a normal run. Only the gate script writes these records, from its own completed run. There is no partial, per-package or Go test-cache reuse.
2. **Affected packages per task, one full gate at the end.** The per-task gate tests only the changed Go packages and the packages that depend on them, without race. The final gate before review stays full, with race and isolation. Any change to go.mod or go.sum, testdata, the gate scripts, or non-Go files that tests may read falls back to the whole suite. Changes under docs/ do not.
3. **The red proof runs only the named test.** ARB-fix's red run executes only the plan's root test and a build, not the whole suite. It still fails closed if the test is missing, is not run, or passes.

## Consequences

- These land after race sharding, since all three change the same script.
- A per-task pass is never reusable as a full-gate pass.
