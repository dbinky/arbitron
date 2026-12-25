# implement model profiles

`workflow.json` uses only bundled default roles. A fresh install creates them at
startup, so there is nothing to create by hand. Each role follows a model tier:
the `model` column is an example of what that tier resolves to, not a pinned id.
`(inherit)` means the deployment's `llm.defaultagentbackend` (claude-code unless
changed). Inspect a role with `arb profile get <alias>`.

| alias | kind | backend | model | effort | tools | follows | used by |
|-------|------|---------|-------|--------|-------|---------|---------|
| coder | agent | claude-code | claude-sonnet-5-5 | default | Read,Write,Edit,Grep,Glob,Bash | Anthropic Sonnet | baseline-tests, impl-task |
| second-judge | agent | codex | gpt-6.2-sol | medium | Read,Write,Grep,Glob,Bash | OpenAI Sol | tamper-judge |
| assessor | chat | (inherit) | claude-sonnet-5-5 | default | (chat: tool-suppressed) | Anthropic Sonnet | impl-assess |

## Prerequisites

- A logged-in Claude Code CLI (`claude`) for the Anthropic roles.
- A logged-in Codex CLI (`codex login`) for the OpenAI judge roles.

## The doer and the judge are different families

The family of a profile is the vendor of its `model`, not its backend.

| doer | judge |
|------|-------|
| `impl-task` (`coder`) — Anthropic | `tamper-judge` (`second-judge`) — OpenAI |

Every pass crosses the deterministic tamper gate before it is pushed or
counted. Only judgeable findings reach the judge; a history rewrite inside the
pass is voided without one.

Completion is decided by `scripts/count-plan-steps.sh`, never by `impl-assess`:
`llm_call` `outputSchema` is not enforced, so only `all_remaining_blocked` is
read, and only when present and true. Before it, `scripts/stall-check.sh`
stops the loop as blocked once 3 consecutive passes tick no checkbox, naming
the unresolved `> BLOCKED` notes in the plans.

Agents only commit; `checkpoint-push-baseline`, `checkpoint-push-impl`, `checkpoint-push-void` and
`finish` push.

- **Following vs pinned** is an admin profile property. A following profile
  tracks its model family's newest release; a pinned one stays on its model id.
- **Each child run pins its models when it is spawned.** A run started by a
  parent pipeline keeps the models it resolved at spawn time.
