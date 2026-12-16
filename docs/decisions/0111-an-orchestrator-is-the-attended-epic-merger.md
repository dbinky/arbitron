# 0111: Until the token split, an orchestrator session is ARB-epic's attended merger

- **Source:** DR-044, question 3 (answered 3A, 2026-12-15, given in the method session and relayed to the books)
- **Status:** Accepted
- **Applies to:** 0009, 0040, ARB-epic's `--merges owner` mode (record 0108)

## Decision

ARB-epic keeps `--merges owner` until the doer token loses pull-request write. The merger in that mode is an orchestrator session outside any doer workspace. Immediately before merging, it re-reads the pull request's base, head and text, and merges with the head pinned. The dispatcher's unattended `--merges auto` still waits for the split.

## Consequences

The window between that read and the merge remains, as it did for an owner's click.
