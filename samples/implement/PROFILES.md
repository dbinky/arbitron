# implement model roles

`workflow.json` references these bundled default roles by alias. A fresh
install seeds them, so there is no profile to create.

| alias | kind | backend | model | used by |
|-------|------|---------|-------|---------|
| coder | agent | claude-code | claude-sonnet-5-5 | baseline-tests, impl-task |
| second-judge | agent | codex | gpt-6.2-sol | tamper-judge |
| assessor | chat | claude-cli | claude-sonnet-5-5 | impl-assess |

`arb profile list` shows the roles as stored on your server.

The roles follow a tier: `coder` follows Anthropic Sonnet, `second-judge` follows OpenAI Sol, `assessor` follows Anthropic Sonnet. The models above are
examples of those tiers, not pins. `(inherit)` on an agent role takes the
deployment's `llm.defaultagentbackend`. The chat role `assessor` does not: with
no backend or connection of its own, it runs through `claude-cli` (the Claude Code
login) whatever the agent backend is.

## Prerequisites

Log in to Claude Code (`claude`) and Codex (`codex login`) on the server.

## The doer and the judge are different families

The family of a profile is the vendor of its `model`, not its backend (spec
§3.4).

| doer | judge |
|------|-------|
| `impl-task` (`coder`), Anthropic | `tamper-judge` (`second-judge`), OpenAI |

Every pass crosses the deterministic tamper gate before it is pushed or
counted. Only judgeable findings reach the judge; a history rewrite inside the
pass is voided without one.

Completion is decided by `scripts/count-plan-steps.sh`, never by `impl-assess`:
`llm_call` `outputSchema` is not enforced, so only `all_remaining_blocked` is
read, and only when present and true. Before it, `scripts/stall-check.sh`
stops the loop as blocked once 3 consecutive passes tick no checkbox, naming
the unresolved `> BLOCKED` notes in the plans.

- **Following vs pinned** is an admin profile property. A following profile
  tracks its model family's newest release; a pinned one stays on its model id.
- **Each child run pins its models when it is spawned.** A run started by a
  parent pipeline keeps the models it resolved at spawn time.

Agents only commit; `checkpoint-push-baseline`, `checkpoint-push-impl`, `checkpoint-push-void` and
`finish` push.
