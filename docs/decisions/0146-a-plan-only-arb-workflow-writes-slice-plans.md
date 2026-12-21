# 0146: a plan-only ARB workflow writes slice plans

- **Source:** DR-067, question 1 (answered 1A, 2026-12-21, by the owner)
- **Status:** Accepted
- **Applies to:** every slice plan and plan revision, the orchestrator's and the method session's

## Decision

A new plan-only ARB workflow takes source documents and a short brief, has a doer draft one slice plan, runs slice-check and a plan critic from another family, and lands the plan through ARB-docfix's pull request. The orchestrator builds it live and proves it on one plan before either session uses it. Until it is proven, plans already drafted continue through ARB-docfix and ARB-slice's critic.

## Consequences

- Plan drafting moves into Arbitron; the sessions write briefs, not plans.
- The workflow can be retired once ARB-epic is proven.
