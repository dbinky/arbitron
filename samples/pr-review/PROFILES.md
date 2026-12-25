# pr-review model roles

`workflow.json` references these bundled default roles by alias. A fresh
install seeds them, so there is no profile to create.

| alias | kind | backend | model | used by |
|-------|------|---------|-------|---------|
| second-judge | agent | codex | gpt-6.2-sol | architect-r1, architect-r2 |
| reviewer | agent | (inherit) | claude-sonnet-5-5 | 10x-r1, 10x-r2, security |
| judge | agent | codex | gpt-6.2-sol | security-2, manager, verify-fix |
| coder | agent | claude-code | claude-sonnet-5-5 | senior-engineer |

`arb profile list` shows the roles as stored on your server.

The roles follow a tier: `second-judge` follows OpenAI Sol, `reviewer` follows Anthropic Sonnet, `judge` follows OpenAI Sol, `coder` follows Anthropic Sonnet. The models above are
examples of those tiers, not pins. `(inherit)` takes the deployment's
`llm.defaultagentbackend`.

## Prerequisites

Log in to Claude Code (`claude`) and Codex (`codex login`) on the server. The review, fix and push steps also need
`gh` on `PATH` with an authenticated login.

## The rule the lineup encodes

**The family that writes never certifies.** Every stage that judges is on a
different model family from the stage it judges:

| stage | writes / decides | checked by |
|---|---|---|
| review panel | `architect-*` (`second-judge`, OpenAI), `10x-*` (`reviewer`, Anthropic) | each other, across rounds |
| security | `security` (`reviewer`, Anthropic: code lens) | `security-2` (`judge`, OpenAI: dependency and configuration lens) |
| **the fix** | **`senior-engineer` (`coder`, Anthropic): the ONLY node that mutates the repo** | **`verify-fix` (`judge`, OpenAI)** |

The manager (`judge`) synthesizes the panel's findings to decide the PR.

The fix row is the one that matters most and was the last to be fixed. Earlier
`senior-engineer` and `verify-fix` shared one profile — the same model, effort
and harness — so the only node that writes code was certified
by its own family, which is exactly the shared-blind-spot case the rest of this
lineup exists to avoid.

It matters more here than anywhere else in the panel for two reasons: the
reviewers only post comments while this node changes the repository, and
`fix-gate` does not gate the push — BOTH paths push, and the verdict only decides
whether the PR comment reads "verified clean" or "pushed but flagged". So
`verify-fix` is an advisory signal on work that ships either way, and a verifier
inclined to agree with itself costs the one signal a human uses to decide whether
to look closely.

## Tool scopes are intent, not a sandbox

A role's tool list states what the node is meant to do. On a claude-code backend
(`reviewer`, when it inherits claude-code) the scoped `Bash(gh:*)` and
`Bash(git:*)` entries are passed through as an allowlist. On the codex backend
(`judge`, `second-judge`) the scope is NOT enforced at all: the backend drops it
and always runs `--dangerously-bypass-approvals-and-sandbox`, so those nodes have
full, unconfirmed shell access and "read-only" holds only because the prompt
says so. The real boundary is the container; see
[`docs/agent-security-model.md`](../../docs/agent-security-model.md).
`coder` and `judge` carry plain `Bash` or codex's unscoped shell because
senior-engineer and verify-fix must run build and test commands. An
opencode-backed override does not parse scoped `Bash(...)` tokens and drops them
silently (`adapter/opencode/toolmap.go`).
