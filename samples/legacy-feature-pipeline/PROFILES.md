# legacy-feature-pipeline model roles

`workflow.json` references these bundled default roles by alias. A fresh
install seeds them, so there is no profile to create.

| alias | kind | backend | model | used by |
|-------|------|---------|-------|---------|
| interviewer | agent | (inherit) | claude-opus-5-5 | brainstorm-spec, brainstorm-design, resolve-deps |
| judge | agent | codex | gpt-6.2-sol | align-designs, align-plans, critique-seed, assess-single-1, assess-paired |
| planner | agent | claude-code | claude-opus-5-5 | produce-plans, seed-ralph |
| coder | agent | claude-code | claude-sonnet-5-5 | baseline-tests, impl-task, refine-single-1, refine-single-2, refine-paired |
| second-judge | agent | codex | gpt-6.2-sol | assess-single-2 |
| rescue | agent | claude-code | claude-opus-5-5 | refine-rescue |
| assessor | chat | claude-cli | claude-sonnet-5-5 | disambiguate-docs, deps-assess, impl-assess, refine-assess |

`arb profile list` shows the roles as stored on your server.

The roles follow a tier: `interviewer` follows Anthropic Opus, `judge` follows OpenAI Sol, `planner` follows Anthropic Opus, `coder` follows Anthropic Sonnet, `second-judge` follows OpenAI Sol, `rescue` follows Anthropic Opus, `assessor` follows Anthropic Sonnet. The models above are
examples of those tiers, not pins. `(inherit)` on an agent role takes the
deployment's `llm.defaultagentbackend`. The chat role `assessor` does not: with
no backend or connection of its own, it runs through `claude-cli` (the Claude Code
login) whatever the agent backend is.

## Prerequisites

Log in to Claude Code (`claude`) and Codex (`codex login`) on the server. The push and PR steps also need
`gh` on `PATH` with an authenticated login.

## The rule the lineup encodes

**The family that writes never certifies.** Every refiner is on the Anthropic
family and every approval comes from OpenAI. The two single-system reviews ask
different questions of the same area, and both approvers share the same OpenAI
family:

| lane | refines | approves |
|------|---------|----------|
| single review 1 (wiring lens) | `coder`, Anthropic | `judge`, OpenAI |
| single review 2 (failure lens) | `coder`, Anthropic | `second-judge`, OpenAI |
| paired integration seam | `coder`, Anthropic | `judge`, OpenAI |

Routing by which box is outstanding also means a withheld approval naturally
sends the same row back to the same refiner next pass, with no extra bookkeeping.

`refine-rescue` (`rescue`) is the stagnation escape hatch. A deterministic
baseline test check follows it and its commit is recorded directly, with no lane
approver; the next iteration re-routes through `select-work` and is assessed
normally.

The planner and the implementer (`impl-task`) are both on the Anthropic family.
Alignment, the seed critique and the approvals are on OpenAI.
