# 0112: The pin-release fix merges on its one judge family

- **Source:** DR-045, question 1 (answered 1A, 2026-12-15)
- **Status:** Accepted
- **Applies to:** ARB-fix fc076733 (the pin-release race fix) only; record 0109

## Decision

The fix merges on Claude's approval and its passing gates, without a second judge family. This applies to this change only; the panel rule stands for every other pass.

## Consequences

The orchestrator publishes the run's two commits (the reproducing test, then the fix) as a pull request and merges it when CI is green.
