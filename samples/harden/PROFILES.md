# harden model profiles

`workflow.json` uses only bundled default roles. A fresh install creates them at
startup, so there is nothing to create by hand. Each role follows a model tier:
the `model` column is an example of what that tier resolves to, not a pinned id.
`(inherit)` means the deployment's `llm.defaultagentbackend` (claude-code unless
changed). Inspect a role with `arb profile get <alias>`.

| alias | kind | backend | model | effort | tools | follows | used by |
|-------|------|---------|-------|--------|-------|---------|---------|
| coder | agent | claude-code | claude-sonnet-5-5 | default | Read,Write,Edit,Grep,Glob,Bash | Anthropic Sonnet | strengthen |
| judge | agent | codex | gpt-6.2-sol | high | Read,Write,Grep,Glob,Bash | OpenAI Sol | tamper-judge, judge-equivalent |

## Prerequisites

- A logged-in Claude Code CLI (`claude`) for the Anthropic roles.
- A logged-in Codex CLI (`codex login`) for the OpenAI judge roles.

## The doer and the judges are different families

The family of a profile is the vendor of its `model`, not its backend.

| doer | judge |
|------|-------|
| `strengthen` (`coder`) — Anthropic | `tamper-judge` (`judge`) — OpenAI |
| `strengthen` (`coder`) — Anthropic | `judge-equivalent` (`judge`) — OpenAI |

Every round crosses the deterministic tamper gate in `--tests-only` mode, so a
source change voids the round without a judge. Only judgeable findings reach
`tamper-judge`. Equivalent-mutant claims reach `judge-equivalent`, which writes
a verdict file: `agent_call` does not enforce `outputSchema`, so the file is
what `record-equivalence` reads.

Mutation tools are not profiles: `scripts/mutation-tools.json` lists each
language's tool, probe and install hint. A missing tool for a changed language
fails the stage at `detect`.

Agents only commit; `checkpoint-push-round` (after a round stands) and `finish` push.

- **Following vs pinned** is an admin profile property. A following profile
  tracks its model family's newest release; a pinned one stays on its model id.
- **Each child run pins its models when it is spawned.** A run started by a
  parent pipeline keeps the models it resolved at spawn time.
