# 0072: The codex route is discovered, so OpenAI defaults follow a tier

- **Source:** DR-024, question 1 (answered 1A, 2026-12-14)
- **Status:** Accepted
- **Applies to:** the model catalog, the bundled default profile list (decisions 0069, 0070)

## Decision

Model catalog discovery covers the codex backend: when codex is installed and logged in, the models it offers are listed under provider `openai`, so the identity policy's `sol` and `astra` rules give them tiers and a default can follow `openai/sol`. The slice that builds it first confirms codex's model list can be read without a model call. If it cannot, the second family's defaults name a fixed model until it can, bumped by hand each release.

## Consequences

The second family's entries in the default list wait for this slice; everything else in the list proceeds without it. With it, both families follow a tier and none goes stale between releases. The fallback, if it is needed, is a stated exception to decision 0070, not a silent one.
