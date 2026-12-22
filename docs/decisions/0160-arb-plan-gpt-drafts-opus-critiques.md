# 0160: ARB-plan: GPT drafts, Opus critiques

- **Source:** the owner, 2026-12-22 ("use GPT as the ARB-plan drafter"), confirmed in the orchestrator's session ("yes, book it")
- **Status:** Accepted
- **Applies to:** 0146; the ARB-plan workflow

## Decision

ARB-plan's drafter runs on the GPT doer profile and its plan critic on the Opus judge profile, so the drafter and critic stay in different families. The workflow records the doer family as `gpt`. This replaces the first build's Opus drafter and GPT critic.

## Consequences

- Plan drafting uses the otherwise idle GPT subscription; Claude judges every plan.
- Plan runs already started keep the profiles in their snapshot.
- Whether the orchestrator's rescue steps also move to GPT Sol is a separate question, still open.
