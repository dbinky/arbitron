# 0039: ARB doers reach no GitHub credential

- **Source:** DR-006, question 1 (answered 1A, 2026-12-09)
- **Status:** Accepted
- **Amends:** [0009](0009-doers-cannot-edit-pull-requests.md): "keeps push rights for its attempt branch" becomes "reaches no GitHub credential"
- **Applies to:** every ARB doer's environment

## Decision

No ARB doer pushes or edits a pull request: `finalize-pr.sh`, a trusted script, pushes the gated commit and opens the PR. So an ARB doer reaches no GitHub credential at all. The repository is public, so cloning needs none.

## Consequences

A doer that ever needs to push needs a new decision.
