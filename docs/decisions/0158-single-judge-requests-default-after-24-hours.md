# 0158: single-judge requests default after 24 hours

- **Source:** the owner, 2026-12-21, directly ("just default after 24h"), asked whether 0157 covers the one-family-left stop (0109)
- **Status:** Accepted
- **Applies to:** 0109, 0157; docs/method/rules.md (risk tiers)

## Decision

The decision request raised when only one family can review an R3 pass (`blocked_no_panel`) is covered by 0157 like any other request. If it is reversible and touches no money, prod outside promotion or another person, its recommendation is taken 24 hours after publication, as a default the owner may reverse.

## Consequences

- Each such request still says whether it is reversible, and its page says when its default takes effect.
