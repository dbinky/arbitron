# 0168: bundled commit-review offers two reviewers

- **Source:** DR-077, question 2 (answered 2A, 2026-12-22, by the owner)
- **Status:** Accepted
- **Applies to:** the bundled commit-review sample; the METHOD-S3 slice

## Decision

The bundled commit-review offers two reviewer choices: `judge` (OpenAI, the default) and `reviewer` (Anthropic). The caller picks the one opposite the commit's author. An old choice name (gpt-sol, opus, sonnet, glm, deepseek) is refused with a message naming the two choices. Copies already installed are unchanged.
