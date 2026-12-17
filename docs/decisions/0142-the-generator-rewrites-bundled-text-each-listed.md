# 0142: the sample generator rewrites bundled descriptions and labels, each one listed

- **Source:** DR-065, question 2 (answered 2A, 2026-12-17)
- **Status:** Accepted
- **Applies to:** 0093 (DR-035); the bundled ARB-* samples

## Decision

The generator may rewrite the bundled ARB-* workflows' descriptions and node labels. Its table lists every rewritten string with its live text, the generation fails if a live text changes, and a test checks that no bundled text names DeepSeek, GLM, Sonnet or a live profile.

## Consequences

About ten listed strings are kept in step with the live graphs.
