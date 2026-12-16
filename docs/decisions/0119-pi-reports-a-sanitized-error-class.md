# 0119: pi's turn failure names a sanitized error class

- **Source:** DR-048, question 3 (answered 3A, 2026-12-15, given in the method session as "take defaults on all open DRs" and relayed to the books)
- **Status:** Accepted
- **Applies to:** adapter/pi; one ARB-fix

## Decision

pi keeps dropping the provider's message, which may carry credentials, but its turn-failure error names the class pi's stream reports (for example rate limit, context length, upstream error, timeout) and the HTTP status where present. A test proves no message text leaks.

## Consequences

Lane decisions stop being made blind; the failover feature can key on the class.
