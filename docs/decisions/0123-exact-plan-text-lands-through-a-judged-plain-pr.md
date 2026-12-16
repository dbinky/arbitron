# 0123: exact plan text lands through a judged plain PR

- **Source:** DR-051, question 1 (answered 1A, 2026-12-15, given in the method session and relayed to the books)
- **Status:** Accepted
- **Applies to:** 0095

## Decision

A slice plan whose text the orchestrator wrote may reach main through a plain PR whose diff is exactly that plan text. ARB-review judges the PR with the same judge families and must-fix rule as ARB-docfix's judge, and it merges only on a pass and green CI. Anything beyond the plan text, such as an edit to another document, still goes through ARB-docfix (0095). A judge's must-fix on a plan is met by the orchestrator's revised text, judged again.

## Consequences

The LunaRoute copy turn is skipped for plans; every plan is still judged before it lands. A PR landing a plan this way cites 0123 in its description.
