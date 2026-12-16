# 0059: Epic-branch PRs merge on a local strict check and known failures

- **Source:** DR-015, question 3 (answered 3A, 2026-12-10)
- **Status:** Accepted
- **Applies to:** PRs into the remote-runners epic branch, until main is merged into it

## Decision

Until main is merged into the epic branch, a PR into it may merge when both hold:

1. The strict redaction check, with the denylist required, passes locally on the PR's diff and its text.
2. Every failing CI test either fails in the branch's recorded baseline, or is shown flaky: the PR does not touch its package, and it passes repeated runs at the PR's head.

Both are recorded in the journal before the merge.

## Consequences

For this branch only, and only until main is merged in, a merge rests on the journal's record instead of green checks. Once main is merged in and the baseline is re-recorded, the ordinary rule (merge only on CI that saw the current target) applies again.
