# 0118: LunaRoute doer steps retry once, 120 seconds apart

- **Source:** DR-048, question 2 (answered 2A, 2026-12-15, given in the method session as "take defaults on all open DRs" and relayed to the books)
- **Status:** Accepted
- **Applies to:** live ARB-docfix (edit), ARB-slice (doer), ARB-review (fixer); a stopgap until the failover feature (0113)

## Decision

Those three steps carry errorBehavior retry, 1 retry, 120 seconds apart. Judges and rescue steps keep no retry, so panel and rescue routing are unchanged.

## Consequences

A failing turn costs one more attempt before the run fails. Saved originals allow the revert when the failover feature lands.
