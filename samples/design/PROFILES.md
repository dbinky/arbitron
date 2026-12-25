# design model profiles

`workflow.json` uses only bundled default roles. A fresh install creates them at
startup, so there is nothing to create by hand. Each role follows a model tier:
the `model` column is an example of what that tier resolves to, not a pinned id.
`(inherit)` means the deployment's `llm.defaultagentbackend` (claude-code unless
changed). Inspect a role with `arb profile get <alias>`.

| alias | kind | backend | model | effort | tools | follows | used by |
|-------|------|---------|-------|--------|-------|---------|---------|
| interviewer | agent | (inherit) | claude-opus-5-5 | high | Read,Write,Grep,Glob,Bash | Anthropic Opus | brainstorm-design |
| judge | agent | codex | gpt-6.2-sol | high | Read,Write,Grep,Glob,Bash | OpenAI Sol | align-designs |

## Prerequisites

- A logged-in Claude Code CLI (`claude`) for the Anthropic roles.
- A logged-in Codex CLI (`codex login`) for the OpenAI judge roles.

## Families

The design brainstorm runs on the Anthropic family and the alignment reviewer on
OpenAI (family is the model vendor, not the backend), so the author and the
reviewer of the design docs are different families. The brainstorm session only
commits locally; `finish` pushes. The alignment agent also only commits.

- **Following vs pinned** is an admin profile property. A following profile
  tracks its model family's newest release; a pinned one stays on its model id.
- **Each child run pins its models when it is spawned.** A run started by a
  parent pipeline keeps the models it resolved at spawn time.
