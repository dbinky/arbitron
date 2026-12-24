# 0173: a 12-run machine cap, 3 runs per orchestrator

- **Source:** owner, in session, 2026-12-23
- **Status:** Superseded by 0180 (it superseded 0137's ARB share of 8)
- **Applies to:** the server's queue caps; every orchestrator's dispatch share

## Decision

The server runs at most 12 runs at once: the global cap and the per-user cap are both 12, down from 40 and 20. Each of the four orchestrators on this host may have 3 runs in flight. A parent waiting on its review counts as one, and a review twin holds its own slot. ARB's two orchestrators therefore hold 6 between them.

**Why:** the host was pinned at 100% CPU, with a load average of 95 to 213 on 24 threads. Nothing in flight was cancelled; each orchestrator drained to its share.

**Note:** most of the kernel time came from 120 orphaned test stubs left by killed test runs, which spun at about 3,000 new processes a second. Releasing them took kernel time from 53% to 10%. The test that leaves them needs its own fix.
