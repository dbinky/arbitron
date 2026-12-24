# 0048: A server setting expires failed and cancelled runs' workspaces

- **Source:** DR-013, question 1 (answered 1B, 2026-12-09, delegated by the owner)
- **Status:** Superseded by [0196](0196-workspace-expiry-is-on-by-default.md)
- **Applies to:** the engine's workspace retention

## Decision

A new server setting removes a failed or cancelled run's workspace once the run has not changed for the configured time. It is off by default. A run being retried or resumed is never expired while it is active.

## Consequences

An engine change, built through an ARB run. Each host's owner decides whether to set it and for how long; it applies to every workflow's failed runs, not only ARB's. Until it ships and is set, failed workspaces stay as today.
