# 0151: Claude Code agents always skip permissions

- **Source:** DR-072, questions 1 and 2 (answered 1B and 2A, 2026-12-21, by the owner)
- **Status:** Accepted
- **Applies to:** adapter/claudecli (batch and interactive agent adapters); the installer and its docs (install README, security.md); METHOD-S1

## Decision

Claude Code agent runs always skip permissions, as the code does today; a profile's allowlist states intent and limits nothing for them, and the OS or container the server runs in is the boundary. The installer, the install docs and security.md are changed to say so: `llm.skippermissions` does not control Claude Code agent runs. That change lands in its own slice. METHOD-S1 carries none of it, only a neutral comment on allowed tools that states what is true today.

## Consequences

- No behaviour changes for any running server; prod's setting needs no change.
- METHOD-S1's review can converge once its text no longer contradicts the code.
