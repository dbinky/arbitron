# 0010: An intent is a commit point

- **Source:** DR-004, question 2 (answered 2A, 2026-12-04)
- **Status:** Accepted
- **Applies to:** ARB-epic's dispatcher cycle

## Context

The ARB-epic design said a read error changes nothing in a cycle except the error count. The dispatcher commits, with each merge or launch intent, the reconciled state that justified it (the slice's status, a request it applied), so a later read error in the same cycle keeps those changes.

## Decision

In a cycle that takes an external action, everything derived from successful reads before the intent is committed with it. A read error after that point changes only the error count and keeps the intent.

## Consequences

- The ARB-epic design states the rule. The code already follows it and is tested.
