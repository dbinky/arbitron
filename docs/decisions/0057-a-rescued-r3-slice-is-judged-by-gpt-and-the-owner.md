# 0057: A rescued R3 slice is judged by GPT and the owner

- **Source:** DR-015, question 1 (answered 1A, 2026-12-10)
- **Status:** Accepted
- **Applies to:** PR #130 (the remote-runners automatic-restart regression), design §8

## Decision

PR #130 is judged by GPT, as R3's one eligible family, and by the owner as the second judge, who reads the diff and approves or voids it. A failing script is never waived either way.

## Consequences

The run stays `blocked_no_panel` until both judges have answered. The owner's read replaces the missing second family for this slice; it does not change who may judge any other pass.
