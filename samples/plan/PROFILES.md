# plan model roles

`workflow.json` references these bundled default roles by alias. A fresh
install seeds them, so there is no profile to create.

| alias | kind | backend | model | used by |
|-------|------|---------|-------|---------|
| planner | agent | claude-code | claude-opus-5-5 | produce-plans, restore-steps, restore-steps-2, restore-steps-3 |
| judge | agent | codex | gpt-6.2-sol | align-plans, align-plans-2, align-plans-3 |
| assessor | chat | claude-cli | claude-sonnet-5-5 | deps-assess, deps-assess-2, deps-assess-3 |
| interviewer | agent | (inherit) | claude-opus-5-5 | resolve-deps, resolve-deps-2 |

`arb profile list` shows the roles as stored on your server.

The roles follow a tier: `planner` follows Anthropic Opus, `judge` follows OpenAI Sol, `assessor` follows Anthropic Sonnet, `interviewer` follows Anthropic Opus. The models above are
examples of those tiers, not pins. `(inherit)` on an agent role takes the
deployment's `llm.defaultagentbackend`. The chat role `assessor` does not: with
no backend or connection of its own, it runs through `claude-cli` (the Claude Code
login) whatever the agent backend is.

## Prerequisites

Log in to Claude Code (`claude`) and Codex (`codex login`) on the server.

The plans are written on the Anthropic family and aligned on OpenAI (spec §3.4:
family is the model vendor, not the backend), so the doer and the reviewer of
the plans are different families. The dependency gates route on
`scripts/deps-count.sh`, never on `deps-assess` fields, because `llm_call`
`outputSchema` is not enforced.

## Timeouts

Agent timeouts are sized for features with 5+ design phases. produce-plans
needed about 2.5h on lunaroute and timed out three times at 3600s, so it is
14400s (4h); align-plans*, restore-steps* are 7200s. `timeoutSeconds` is a
static int on the node (it cannot be templated from a computed value), so the
values are generous rather than derived from the phase count. Raise them here
and in `workflow.json` together if larger features still time out.

Following vs pinned is an admin profile property. Each child run pins its models
when it is spawned. Agents and the resolve-deps session only commit; the
`checkpoint-push*` nodes and `finish` push.
