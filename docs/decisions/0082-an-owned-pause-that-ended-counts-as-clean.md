# 0082: An owned pause that ended counts as clean

- **Source:** DR-028, question 2 (answered 2A, 2026-12-14: the owner took the recommended answer on every open request)
- **Status:** Accepted
- **Applies to:** promote-prod.sh, the drain (design 2026-12-09-promote-prod, step 4) and the resume step

## Decision

A pause does not stop the node in flight, so an owned pause that lands in an instance's last node can end `completed` or `failed`. In a clean sweep, an owned pause that is now `completed`, `failed` or `cancelled` counts as clean; it is listed in the report and left out of the resume step. Any other state (running, waiting, queued) still fails the sweep. The design's drain rule is amended to say so.

## Consequences

A promotion that catches an instance in its last node no longer times out. Someone resuming an owned pause by hand still fails the sweep.
