# 0120: 0116's gate change lands as one bootstrap PR that also admits bats root tests

- **Source:** DR-049, question 1 (answered 1A, 2026-12-15, given in the method session and relayed to the books)
- **Status:** Accepted
- **Applies to:** 0096, 0098, 0116; scripts/arb/lib/slice-check.sh and gates.sh

## Decision

The change for 0116 is built by hand, test-first, and reviewed by a model family other than its author's, like #149 and #184. Besides 0116's repository-path entry points, it lets a root test be a bats test, named as `tests/arb/<file>.bats` plus the test's exact name; that test's body must name the entry path. After it merges and is synced to the live @lib/arb, every gate change is an ordinary ARB-slice (0096).

## Consequences

One more hand-built gate PR, the last. METHOD-P0a, CI-S1 and the plugin-skill slices wait for it to be merged and live.
