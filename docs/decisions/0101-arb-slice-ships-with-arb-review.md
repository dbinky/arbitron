# 0101: The bundled ARB-slice ships with ARB-review, once ARB-review's panel follows the families present

- **Source:** DR-038, question 1 (answered 1A, 2026-12-15)
- **Status:** Accepted
- **Applies to:** decision 0094; the bundled ARB samples; the live ARB-review and ARB-slice
- **Amended by:** 0142 (DR-065 question 2, answered 2A): "only profile and family-literal rewrites" now also allows the listed description and label rewrites, each with its live text; any route rewrite still needs its own decision.

## Decision

Decision 0094 is amended: ARB-slice does not ship before ARB-review, because every ARB-slice run spawns ARB-review and waits for it. The orchestrator changes the live ARB-review so its judge panel is built from the families the install has, and ARB-slice passes its doer's family instead of the literal `deepseek`. ARB-slice and ARB-review then ship together through the generator, with only profile and family-literal rewrites (0093). ARB-fix, ARB-docfix, ARB-baseline and ARB-gate-smoke ship now.

## Consequences

The method's done-check (a fresh install runs the goal skill end to end) waits for the live panel change, which follows the epic's critical path.
