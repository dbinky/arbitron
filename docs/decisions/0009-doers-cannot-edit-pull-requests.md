# 0009: Doers cannot edit pull requests

- **Source:** DR-004, question 1 (answered 1A, 2026-12-04)
- **Status:** Accepted
- **Amended by:** 0108 and 0111. Until the token split, attended ARB-epic merges are performed by an orchestrator session (re-reading base, head and text, head pinned), not the owner; the dispatcher's unattended merges still wait for the token split.
- **Applies to:** ARB-epic's merge rule; the token a doer's workspace can reach

## Context

GitHub's merge call pins the head commit and nothing else. Between the dispatcher's last read of a pull request and its merge, anyone who can edit the pull request can retarget it or change its text. The dispatcher detects an off-branch landing (`foreign_merge`) and changed text (`text_changed`) after the fact, but detection is not prevention.

## Decision

Pull requests are opened and edited only through the trusted publish path and the dispatcher. The token a doer's workspace can reach keeps push rights for its attempt branch and loses pull-request write. The merge window then remains only for the owner and the dispatcher.

## Consequences

- A token split, and a change to the publish step so it uses the trusted token. Until both land, the detection described above remains the only guard, and ARB-epic's first unattended merge waits on them.
- Reversible: restore the scope.
