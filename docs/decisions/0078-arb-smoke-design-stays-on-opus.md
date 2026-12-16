# 0078: ARB-smoke's design step stays on Opus

- **Source:** DR-029, question 4 (answered 4B, 2026-12-14, the owner's answer relayed verbatim by the method session: "4B, keep it on Opus")
- **Status:** Accepted
- **Applies to:** ARB-smoke's run-design step (`ARB-design-opus`)

## Decision

ARB-smoke's design step stays on `ARB-design-opus`. It is the only design use in the ARB-* set, and its Claude use is negligible.

## Consequences

No profile or smoke change. The smoke checks proven on Opus stand as they are.
