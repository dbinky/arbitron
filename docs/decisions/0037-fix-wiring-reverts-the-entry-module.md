# 0037: For ARB-fix, wiring reverts the entry module

- **Source:** DR-012, question 3 (answered 3B, 2026-12-08)
- **Status:** Accepted
- **Applies to:** the wiring gate for ARB-fix dashboard roots

## Decision

For ARB-fix, a third tree is the head with only the plan's `entry_module` restored to its red version. The root must fail there in all three runs. The probe of [0033](0033-vitest-evidence-from-the-run.md) stays for feature slices, where the entry may be new.

## Consequences

Three more short runs per check. This shows that the planned module's change is necessary, not that it alone is sufficient.
