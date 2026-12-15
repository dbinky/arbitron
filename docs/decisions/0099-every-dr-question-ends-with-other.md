# 0099: Every decision request question ends with “Other: see note”

- **Source:** The owner's instruction, 2026-12-15 (no request)
- **Status:** Accepted
- **Applies to:** docs/decision-requests (README, template); docs/method/decision-requests.md

## Decision

Every question on a decision request ends with one more option after the real ones: *Other: see note*, with the next letter (after A and B it is C). Picking it means none of the options, and the question's note says what to do instead; the page asks for that note while it is empty. The answer line is unchanged in form (`1C`, then `Note 1: ...`). A record for an Other answer states the owner's note as the decision.

## Consequences

Pages already answered are not changed. Requests from DR-037 on carry the option; the method page changes through ARB-docfix (0095).
