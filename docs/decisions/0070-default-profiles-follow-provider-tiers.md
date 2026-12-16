# 0070: Default profiles follow provider tiers

- **Source:** DR-023, question 3 (answered 3A, 2026-12-14)
- **Status:** Accepted
- **Applies to:** the default profile list

## Decision

Each default profile follows a provider tier, as the seven shipped profiles do today, instead of naming a fixed model version. Effort and context window are set per role.

## Consequences

No default goes stale between releases. A tier's model can change under an adopter between runs; an adopter who needs a fixed model pins their own profile, which the defaults never overwrite.
