# 0047: The trusted path uses a copy of the owner's existing login

- **Source:** DR-006, question 3 (answered 3C, 2026-12-09; "move" read as copy, delegated by the owner)
- **Status:** Accepted
- **Amended by:** 0111 (DR-044 question 3, answered 3A): until the doer token loses pull-request write, attended ARB-epic merges are performed by an orchestrator session outside any doer workspace, not the owner; the dispatcher's unattended merges still wait for the token split.
- **Applies to:** the trusted publish path of 0040 (finalize-pr, the dispatcher's merge and pull-request edits)

## Decision

The trusted user of 0040 gets a copy of the owner's existing GitHub login. The original stays where it is, because the non-ARB workflows on prod push with it and the goal forbids changing them. No new token is created.

## Consequences

- Nothing new to create or rotate.
- The copy is as broad as the original: every repository the owner can reach, with repo, workflow, gist and read:org scopes.
- While the original stays readable by the server's user, a doer can still read the same token there. The separate user of 0040 then keeps the trusted scripts' copy out of a doer's reach, but not the token itself. So the split does not yet let ARB-epic merge unattended: unattended dispatcher merges wait for the split, as 0009 requires. Every merge waiting for the owner is superseded by 0111 for attended merges: until the split, an orchestrator session performs them, and who attends the merge is settled there; the hold on unattended merges stands until the token split. Closing the unattended gap needs the original moved out of the server user's reach, which changes the non-ARB workflows, or a narrower token (DR-006 3A or 3B); either is a new decision.
