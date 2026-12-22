# 0169: bundled spec interview uses the default interviewer

- **Source:** DR-077, question 3 (answered 3A, 2026-12-22, by the owner)
- **Status:** Accepted
- **Applies to:** the bundled spec and legacy-feature-pipeline samples; the METHOD-S3 slice

## Decision

The bundled spec interview uses the default interviewer (Anthropic) in place of the Codex lane, so it runs on a fresh install. Turn-taking, the approved spec and the separate push step are unchanged. Copies already installed are unchanged.
