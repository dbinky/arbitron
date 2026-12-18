# 0102: On a two-family install, the bundled ARB-fix's R3 pass follows the one-family-left rule

- **Source:** DR-039, question 1 (answered 1A, 2026-12-15, given in the method session and relayed to the books)
- **Status:** Accepted
- **Superseded by:** 0109 (DR-044 question 1, answered 1A): the owner holds no judge seat; after GPT's review the run stops `blocked_no_panel` and the orchestrator raises one decision request, which the owner answers without reading the diff.
- **Amended by:** 0110 (DR-044 question 2, answered 2A): the bundled ARB-fix is to carry a second listed route rewrite, `elig-rescue` sending a rescued or unknown-history R3 pass to GPT's review instead of the early stop, so every R3 pass gets its review before the stop.
- **Amended by:** 0141 (DR-065 question 1, answered 1A): both route rewrites still apply, but a review over fix_budget takes the existing promotion branch to ARB-slice before either can reach the one-family stop, so it raises no decision request.
- **Applies to:** METHOD-S4; decisions 0076, 0093, 0094

## Decision

The samples generator also rewrites the bundled ARB-fix's second-judge pick so that, with no third family, an R3 pass takes the live workflow's existing "none" route: GPT reviews, the run stops, and the owner reads the change as the second judge. The alias table lists this as a route rewrite beside 0093's profile and family-literal rewrites, and the drift test checks it. The R3 rule in docs/method/rules.md is unchanged; its one-family-left clause already covers this case.

## Consequences

Every R3 fix on a default install waits for the owner's read — superseded by 0109: the run stops after GPT's review and the orchestrator raises one decision request; the owner never reads the diff. The bundled ARB-fix is to carry two listed route rewrites, both planned in METHOD-S4 and in no table or bundle yet: `pick-judge2` to `none` (0102) and `elig-rescue` to GPT's review for rescued or unknown-history R3 passes (0110), followed by the 0109 stop. No panel ever puts the same family in both judge seats. Route rewrites are allowed only when listed in the table.
