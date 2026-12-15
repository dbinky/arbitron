# 0077: GPT profiles follow the Sol tier, pinned to gpt-6.2-sol until then

- **Source:** DR-029, question 3 (answered 3A with an interim pin, 2026-12-14, the owner's direction relayed by the method session: "use 6.2-sol now and follow the tier")
- **Status:** Accepted
- **Applies to:** `ARB-judge-gpt`, `ARB-rescue-sol`

## Decision

The GPT profiles follow the `openai/sol` tier once the catalog fix (#171) is merged and promoted and following is confirmed to work on both the pi and codex routes. Until then they pin `gpt-6.2-sol`. `gpt-6.3-sol` is refused on the subscription's ChatGPT-account route (checked 2026-12-14 through pi with its catalog refreshed, and absent from codex 0.177.1), and `gpt-6.2-sol` works on both.

## Consequences

`ARB-judge-gpt` moves from `gpt-6.1-sol` to `gpt-6.2-sol` now (same family, so no judging rule changes). When the tier is followed, the subscription's account check selects only models it can run, so `gpt-6.3-sol` is taken up when the subscription offers it.
