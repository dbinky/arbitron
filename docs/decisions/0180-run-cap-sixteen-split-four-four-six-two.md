# 0180: the run cap is 16, split 4, 4, 6 and 2

- **Source:** owner, 2026-12-24 (overnight)
- **Status:** Superseded by 0188
- **Supersedes:** 0173

## Decision

The server's global and per-user run caps go from 12 to 16. Each orchestrator keeps to its share, counting runs that are running, waiting or paused (a parent waiting on its review counts): this project's two orchestrators get 4 each, and the other two projects on the host get 6 and 2. Nothing is cancelled to meet a lower share; runs drain.

## Consequences

The ARB total is 8. The earlier load came mostly from leaked test processes, not the run count; the owner reviews temperature and load after the night at this level.
