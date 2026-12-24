# 0178: org and edge sign-in discovery stays a fail-fast exception

- **Source:** owner, DR-078 question 3 (A), 2026-12-24
- **Status:** Accepted
- **Applies to:** server startup in org and edge authentication modes

## Decision

The rule that startup makes no network call before readiness covers runner sources, model catalogs and provider probes. It does not cover issuer discovery in org and edge modes: startup keeps contacting the issuer and still fails fast if it can't. Local mode makes no such call.
