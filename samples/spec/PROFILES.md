# spec model roles

`workflow.json` references these bundled default roles by alias. A fresh
install seeds them, so there is no profile to create.

| alias | kind | backend | model | used by |
|-------|------|---------|-------|---------|
| interviewer | agent | (inherit) | claude-opus-5-5 | brainstorm-spec |

`arb profile list` shows the roles as stored on your server.

The roles follow a tier: `interviewer` follows Anthropic Opus. The models above are
examples of those tiers, not pins. `(inherit)` takes the deployment's
`llm.defaultagentbackend`.

## Prerequisites

Log in to Claude Code (`claude`) on the server.

The spec interview is the only model step. It commits locally only; `finish`
pushes. The role has no `Edit`, so the spec is written whole. There is no
doer/judge pair in this stage.

- **Following vs pinned** is an admin profile property. A following profile
  tracks its model family's newest release; a pinned one stays on its model id.
- **Each child run pins its models when it is spawned.** A run started by a
  parent pipeline keeps the models it resolved at spawn time.
