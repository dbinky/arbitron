# 0069: The default profiles name two families

- **Source:** DR-023, question 2 (answered 2B, 2026-12-14)
- **Status:** Accepted
- **Applies to:** the default profile list, profile validation, the `adopt` skill

## Decision

The defaults name two model families: doers and toil on one, judges on the other (for example Anthropic, and OpenAI through the codex backend). A role whose family has no working login or connection is "defined, not runnable", and validation says exactly what to add. The `adopt` skill walks the adopter through it.

## Consequences

The method's rule that a judge is never the doer's family holds by default; it is never silently degraded. A fresh install needs two vendor logins before the ARB-* samples run. Stage pipelines that need only one family still run on one.
