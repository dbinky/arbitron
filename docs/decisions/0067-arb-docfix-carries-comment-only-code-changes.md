# 0067: ARB-docfix carries changes that only edit comments in code

- **Source:** DR-022, question 1 (answered 1A, 2026-12-14)
- **Status:** Accepted
- **Applies to:** ARB-docfix, `@lib/arb/docs-check.sh`

## Decision

ARB-docfix's docs check also accepts a changed file outside `docs/` and the top-level `*.md`, when a script shows that every added and removed line in it is a comment in that file's language (shell and YAML `#`, Go `//` and `/* */`, TypeScript `//`), and the tests for the touched package or script pass on the checked commit. A line the script cannot classify (a heredoc, a string that looks like a comment) fails the check; the doer is told to file a GAP. The judge stays another model family, and the check runs again on the approved commit before the push.

## Consequences

Comment fixes such as the `--restore` wording in `scripts/arb/lib/arb-admission.sh` reach main through ARB, and the repo then matches the live private library copy. The mode is bootstrap library work, built by hand with bats tests and reviewed by another model family, before that fix goes through it.
