# 0050: The attempt branch is pushed after every accepted pass

- **Source:** DR-013, question 3 (answered 3A, 2026-12-09, delegated by the owner)
- **Status:** Accepted
- **Applies to:** ARB-slice and every ARB workflow that commits passes on `arb/<slug>`

## Decision

A trusted script pushes `arb/<slug>` after each pass the gates accept, without opening a pull request. A halted or failed run resumes from origin, as `init.sh` already does when the branch exists there.

## Consequences

One trusted push per accepted pass. The branch is public while work is in progress. Doers still reach no credential (0039).
