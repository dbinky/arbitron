# 0199: system_config reports backend health as not yet checked before readiness

- **Source:** DR-087, answered 1A by default at 2026-12-26 12:00 UTC
- **Status:** Accepted

## Decision

Before readiness, the `system_config` tool answers as usual and reports each backend's health as "not yet checked", a state distinct from healthy and failed. It launches no harness probe. After readiness, the next call checks backend health as today.

## Consequences

This closes the last path the startup slice's review found by which a harness could be probed before the transport is ready (records 0176 to 0179, 0195). The health checker's launches go through the same counted runner as the rest of startup, so the slice's pipe-based regression can prove zero launches before readiness. The startup slice's plan is revised in a seventh round for this.
