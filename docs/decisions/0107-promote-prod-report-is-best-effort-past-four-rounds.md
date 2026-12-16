# 0107: promote-prod's owner report ships after one last scoped review, with the hold as backstop

- **Source:** DR-043, question 1 (answered 1A, 2026-12-15)
- **Status:** Accepted
- **Applies to:** decision 0088

## Decision

The three review-4 findings are fixed test-first: the hook's journal write is isolated so a persistent journal failure cannot stop the inventory; every possibly-paused root's descendants are listed; termination signals are ignored while the hook's cleanup runs. One last cross-family review checks only that change for regressions. The script header and the runbook state that the report is best effort beyond these cases: the hold flag and the journal's pause intents are the backstop, and when the report says its inventory is incomplete the owner checks paused runs by hand.

## Consequences

An exotic failure can still leave the owner's list incomplete, with the hold flag still up. promote-prod's PR and the dev dry run proceed.
