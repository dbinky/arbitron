# 0155: two plan rounds, then build

- **Source:** the owner, 2026-12-21, directly ("adopt all four")
- **Status:** Accepted
- **Applies to:** ARB-docfix; docs/method/rules.md

## Decision

A plan's judge gets at most two rounds. If it still has must-fix findings when the second round ends, the plan lands anyway, with those findings appended under "Open plan findings (review focus)". The doer treats each one as a constraint, and the code review checks each one. A finding that needs a decision still halts with GAP: or DECISION:, and a failing script still blocks. If the build hits the same finding again, it becomes a decision request.

## Consequences

- ARB-docfix's `max_rounds` is 2. When the rounds run out on a change to exactly one `docs/slices/*.md` file, `plan-focus.sh` appends the findings and commits them; the docs check runs again and the PR opens (outcome `pr_open_findings`). Any other change ends `rounds_exhausted` as before.
- ARB-epic's plans loop keeps its three critic rounds for now, because `epic-dispatch.sh --approve` pins plans only on a critic approval. Changing that is library work and goes through a slice.
