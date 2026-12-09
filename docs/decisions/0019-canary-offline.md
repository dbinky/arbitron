# 0019: ARB-canary makes no real LLM call

- **Source:** DR-005, question 5 (answered 5A, 2026-12-04)
- **Status:** Accepted
- **Applies to:** ARB-canary's policy

## Decision

ARB-canary skips the `llm` scenario: an authorized skip, recorded in the evidence. A key is never handed to an untrusted build. A real call is tested only on dev, against `main` builds, where it is opt-in.

## Consequences

No real-model check of a candidate before it merges. A metering proxy would be needed to change this.
