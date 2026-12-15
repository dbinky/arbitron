# 0102: On a two-family install, the bundled ARB-fix's R3 pass follows the one-family-left rule

- **Source:** DR-039, question 1 (answered 1A, 2026-12-15, given in the method session and relayed to the books)
- **Status:** Accepted
- **Applies to:** METHOD-S4; decisions 0076, 0093, 0094

## Decision

The samples generator also rewrites the bundled ARB-fix's second-judge pick so that, with no third family, an R3 pass takes the live workflow's existing "none" route: GPT reviews, the run stops, and the owner reads the change as the second judge. The alias table lists this as a route rewrite beside 0093's profile and family-literal rewrites, and the drift test checks it. The R3 rule in docs/method/rules.md is unchanged; its one-family-left clause already covers this case.

## Consequences

Every R3 fix on a default install waits for the owner's read. No panel ever puts the same family in both judge seats. Route rewrites are allowed only when listed in the table, as this one is.
