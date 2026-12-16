# 0074: The drain ignores the server's own layout browser

- **Source:** DR-028, question 1 (answered 1A, 2026-12-14)
- **Status:** Accepted
- **Applies to:** promote-prod.sh, the drain (design 2026-12-09-promote-prod, step 4)

## Decision

A clean sweep's "the server's main process has no children" rule ignores exactly one kind of child: the server's own layout browser. A child counts as that browser only when all three hold: its executable is the server's layout browser (the configured path, or the one the server detected), it runs with the browser-automation pipe flag, and its profile directory is one the automation library created. Any other child, including a second browser or a lookalike that misses any of the three, still fails the sweep. The design's drain rule is amended to say so.

## Consequences

A layout render in flight when the server stops is lost; it ends failed and can be retried. Promotions no longer wait forever on a server that has arranged a workflow since it started. The rule is enforced by the script and tested with bats, including lookalikes that must still block.
