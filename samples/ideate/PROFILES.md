# ideate model profiles

`workflow.json` uses only bundled default roles. A fresh install creates them at
startup, so there is nothing to create by hand. Each role follows a model tier:
the `model` column is an example of what that tier resolves to, not a pinned id.
`(inherit)` means the deployment's `llm.defaultagentbackend` (claude-code unless
changed). Inspect a role with `arb profile get <alias>`.

| alias | kind | backend | model | effort | tools | follows | used by |
|-------|------|---------|-------|--------|-------|---------|---------|
| interviewer | agent | (inherit) | claude-opus-5-5 | high | Read,Write,Grep,Glob,Bash | Anthropic Opus | jam |

## Prerequisites

- A logged-in Claude Code CLI (`claude`) for the Anthropic roles.

## Notes

The jam is the only model step. It runs on an agent profile, not a chat one,
because it reads the repo to ground the conversation and, on request, writes
and commits the idea doc. `Bash` covers `git log`/`git show` and the local
commit; the push happens in the `finish` script. The tool list has no `Edit`,
so the doc is written whole and rewritten whole on each revision. The role is
in the Anthropic family; there is no doer/judge pair in this stage.

- **Following vs pinned** is an admin profile property. A following profile
  tracks its model family's newest release; a pinned one stays on its model id.
- **Each child run pins its models when it is spawned.** A run started by a
  parent pipeline keeps the models it resolved at spawn time, even if a profile
  is edited while it runs.
