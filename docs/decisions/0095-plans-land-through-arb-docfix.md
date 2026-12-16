# 0095: Slice plans written outside ARB-epic land through ARB-docfix

- **Source:** DR-036, question 1 (answered 1A, 2026-12-15)
- **Status:** Accepted
- **Applies to:** slice plans the orchestrator writes; ARB-docfix

## Decision

The orchestrator writes the plan and has it reviewed by another model family; ARB-docfix lands it on the target, with its own docs checks and judged pass. Plans are not bookkeeping and are never merged by hand.

## Consequences

One more short run per plan.
