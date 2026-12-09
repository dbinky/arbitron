# 0047: The trusted path uses a copy of the owner's existing login

- **Source:** DR-006, question 3 (answered 3C, 2026-12-09; "move" read as copy, delegated by the owner)
- **Status:** Accepted
- **Applies to:** the trusted publish path of 0040 (finalize-pr, the dispatcher's merge and pull-request edits)

## Decision

The trusted user of 0040 gets a copy of the owner's existing GitHub login. The original stays where it is, because the non-ARB workflows on prod push with it and the goal forbids changing them. No new token is created.

## Consequences

- Nothing new to create or rotate.
- The copy is as broad as the original: every repository the owner can reach, with repo, workflow, gist and read:org scopes.
- While the original stays readable by the server's user, a doer can still read the same token there. The separate user of 0040 then keeps the trusted scripts' copy out of a doer's reach, but not the token itself. So the split does not yet let ARB-epic merge unattended: every merge still waits for the owner, as 0009 requires until the split lands. Closing that gap needs the original moved out of the server user's reach, which changes the non-ARB workflows, or a narrower token (DR-006 3A or 3B); either is a new decision.
