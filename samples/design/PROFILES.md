# design model roles

`workflow.json` references these bundled default roles by alias. A fresh
install seeds them, so there is no profile to create.

| alias | kind | backend | model | used by |
|-------|------|---------|-------|---------|
| interviewer | agent | (inherit) | claude-opus-5-5 | brainstorm-design |
| judge | agent | codex | gpt-6.2-sol | align-designs |

`arb profile list` shows the roles as stored on your server.

The roles follow a tier: `interviewer` follows Anthropic Opus, `judge` follows OpenAI Sol. The models above are
examples of those tiers, not pins. `(inherit)` takes the deployment's
`llm.defaultagentbackend`.

## Prerequisites

Log in to Claude Code (`claude`) and Codex (`codex login`) on the server.

The design brainstorm runs on the Anthropic family and the alignment on OpenAI
(spec §3.4: family is the model vendor, not the backend), so the doer and the
reviewer of the design docs are different families. The brainstorm and the
alignment only commit; `finish` pushes.
