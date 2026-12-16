# 0129: a legacy pending default that matches the old stock counts as stock

- **Source:** DR-055, question 1 (answered 1A, 2026-12-16, by the owner)
- **Status:** Accepted
- **Applies to:** METHOD-S1 (the bundled default profiles); 0073, 0124

## Decision

On upgrade, a legacy pending default-seed row whose source is empty, whose values equal the old stock profile, and that has no stored profile counts as the stock default. It is rewritten to the first config.yaml candidate for that role (source `config`), or, with none, to the current bundled entry (source `bundled`).

## Consequences

- 0124 holds on every upgrade: a pending stock `coder` becomes the current config.yaml `coder` if one is defined, otherwise the bundled Sonnet `coder`.
- A stock Opus coder that was removed from config.yaml while still pending becomes Sonnet. An admin can re-point it at any time.
