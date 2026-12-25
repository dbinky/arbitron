# plan model profiles

`workflow.json` uses only bundled default roles. A fresh install creates them at
startup, so there is nothing to create by hand. Each role follows a model tier:
the `model` column is an example of what that tier resolves to, not a pinned id.
`(inherit)` means the deployment's `llm.defaultagentbackend` (claude-code unless
changed). Inspect a role with `arb profile get <alias>`.

| alias | kind | backend | model | effort | tools | follows | used by |
|-------|------|---------|-------|--------|-------|---------|---------|
| planner | agent | claude-code | claude-opus-5-5 | high | Read,Write,Grep,Glob,Bash | Anthropic Opus | produce-plans, restore-steps, restore-steps-2, restore-steps-3 |
| judge | agent | codex | gpt-6.2-sol | high | Read,Write,Grep,Glob,Bash | OpenAI Sol | align-plans, align-plans-2, align-plans-3 |
| assessor | chat | (inherit) | claude-sonnet-5-5 | default | (chat: tool-suppressed) | Anthropic Sonnet | deps-assess, deps-assess-2, deps-assess-3 |
| interviewer | agent | (inherit) | claude-opus-5-5 | high | Read,Write,Grep,Glob,Bash | Anthropic Opus | resolve-deps, resolve-deps-2 |

## Prerequisites

- A logged-in Claude Code CLI (`claude`) for the Anthropic roles.
- A logged-in Codex CLI (`codex login`) for the OpenAI judge roles.

## Families

The plans are written on the Anthropic family and aligned on OpenAI (family is
the model vendor, not the backend), so the author and the reviewer of the plans
are different families. The dependency gates route on `scripts/deps-count.sh`,
never on `deps-assess` fields, because `llm_call` `outputSchema` is not enforced.

## Timeouts

Agent timeouts are sized for features with 5+ design phases. produce-plans
needed about 2.5h on lunaroute and timed out three times at 3600s, so it is
14400s (4h); align-plans*, restore-steps* are 7200s. `timeoutSeconds` is a
static int on the node (it cannot be templated from a computed value), so the
values are generous rather than derived from the phase count. Raise them here
and in `workflow.json` together if larger features still time out.

Agents and the resolve-deps session only commit; the `checkpoint-push*` nodes
and `finish` push.

- **Following vs pinned** is an admin profile property. A following profile
  tracks its model family's newest release; a pinned one stays on its model id.
- **Each child run pins its models when it is spawned.** A run started by a
  parent pipeline keeps the models it resolved at spawn time.
