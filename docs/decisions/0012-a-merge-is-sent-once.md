# 0012: A merge is sent once

- **Source:** DR-004, question 4 (answered 4A, 2026-12-04)
- **Status:** Accepted
- **Applies to:** ARB-epic's dispatcher cycle

## Context

The design forbade relaunching a launch automatically but said nothing about merges. Re-sending a merge whose answer was lost made the record of which text each send was authorised for, and who merged, fragile: review kept finding edge cases in it.

## Decision

A sent merge is never sent again, and GitHub's record resolves it:

- a merged record settles it;
- a definite refusal, with the pull request then shown open, clears it;
- an unanswered send whose pull request is seen open for six consecutive cycles is settled as not merged, and only then may a fresh send follow;
- a merge GitHub answered but never shows stops a plans merge, or blocks the slice for the orchestrator.

A slice waiting on its merge holds up no other work.

## Consequences

- About six cycles of delay after a lost answer that did not merge.
- The dispatcher (#66) already follows this rule; the ARB-epic design states it.
