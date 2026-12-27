# harden model roles

`workflow.json` references these bundled default roles by alias. A fresh
install seeds them, so there is no profile to create.

| alias | kind | backend | model | used by |
|-------|------|---------|-------|---------|
| coder | agent | claude-code | claude-sonnet-5-5 | strengthen |
| judge | agent | codex | gpt-6.2-sol | tamper-judge, judge-equivalent |

`arb profile list` shows the roles as stored on your server.

The roles follow a tier: `coder` follows Anthropic Sonnet, `judge` follows OpenAI Sol. The models above are
examples of those tiers, not pins. `(inherit)` takes the deployment's
`llm.defaultagentbackend`.

## Prerequisites

Log in to Claude Code (`claude`) and Codex (`codex login`) on the server.

## The doer and the judges are different families

The family of a profile is the vendor of its `model`, not its backend (spec
§3.4).

| doer | judge |
|------|-------|
| `strengthen` (`coder`), Anthropic | `tamper-judge` (`judge`), OpenAI |
| `strengthen` (`coder`), Anthropic | `judge-equivalent` (`judge`), OpenAI |

Every round crosses the deterministic tamper gate in `--tests-only` mode, so a
source change voids the round without a judge. Only judgeable findings reach
`tamper-judge`. Equivalent-mutant claims reach `judge-equivalent`, which writes
a verdict file: `agent_call` does not enforce `outputSchema`, so the file is
what `record-equivalence` reads.

Mutation tools are not profiles: `scripts/mutation-tools.json` lists each
language's tool, probe and install hint. A missing tool for a changed language
fails the stage at `detect`.

- **Following vs pinned** is an admin profile property. A following profile
  tracks its model family's newest release; a pinned one stays on its model id.
- **Each child run pins its models when it is spawned.** A run started by a
  parent pipeline keeps the models it resolved at spawn time.

Agents only commit; `checkpoint-push-round` (after a round stands) and `finish` push.
