# 0154: a plan gets one review

- **Source:** the owner, 2026-12-21, directly ("adopt all four"), after the orchestrator measured where slice time went: most of it was plan rounds, not gates or code review
- **Status:** Accepted
- **Applies to:** ARB-docfix, ARB-slice; docs/method/rules.md

## Decision

A slice plan is reviewed once, by the ARB-docfix judge that lands it. ARB-slice's plan critic runs only on R3 slices, and only once: after one revision for its findings, the slice is dispatched with `plan_critic: done` and the critic is skipped. slice-check still runs on every slice; it is a script, and scripts are never waived.

## Consequences

- R1 and R2 slices go from the landed plan straight to the build.
- Live: ARB-slice's `critic-due` conditional (tier R3 and `plan_critic` not `done`).
