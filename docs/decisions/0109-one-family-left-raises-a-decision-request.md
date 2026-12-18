# 0109: When only one judge family is left, the run stops and raises a decision request

- **Source:** DR-044, question 1 (answered 1A, 2026-12-15, given in the method session and relayed to the books)
- **Status:** Accepted
- **Replaces:** the owner's second-judge seat in rules.md's one-family-left clause, 0058 and 0102 (record 0108)
- **Amended by:** 0141 (DR-065 question 1, answered 1A): in ARB-fix, live and bundled, a review over fix_budget promotes the fix to ARB-slice before this stop and raises no decision request; the larger slice gets its own review and, if it is R3 with one family, its own stop and decision request.

## Decision

A pass that cannot seat two judges from families other than its doer's stops, as today (`blocked_no_panel`), after the one eligible family reviews. The orchestrator then writes a decision request naming what could not be judged, that judge's verdict and the gate results, with three options: add a family for this change, accept the single judge for this change, or drop it. The owner answers the decision and never reviews the diff.

## Consequences

One decision request per such pass, and the change waits for its answer. The panel rule is not weakened: accepting a single judge is the owner's recorded decision for that change only.
