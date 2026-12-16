# 0121: the 0119 error-class fix runs once on a GPT doer

- **Source:** DR-050, question 1 (answered 1A, 2026-12-15, given in the method session and relayed to the books)
- **Status:** Accepted
- **Applies to:** 0113, 0119; ARB-fix

## Decision

The ARB-fix that builds 0119 (the pi adapter names a sanitized error class when a turn fails) runs once with its doer on GPT, because a LunaRoute doer would hit the failure it is meant to diagnose. No family judges its own work: the tamper judge and one reviewer are Claude, the other reviewer is GLM (see 0122). Every other run keeps its LunaRoute doer (0113).

## Consequences

The live ARB-fix is changed for that one trigger and restored right after; the instance keeps the routing it started with.
