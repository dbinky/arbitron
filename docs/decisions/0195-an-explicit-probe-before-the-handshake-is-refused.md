# 0195: an explicit probe or discovery request before the stdio handshake is refused

- **Source:** owner, DR-084 answer 1A, 2026-12-24
- **Status:** Accepted

## Decision

On the standalone stdio server, an explicit `runner_source_probe` or explicit model discovery request that arrives before the client's `notifications/initialized` returns a retryable "runner inventory not ready" error. It launches no harness and makes no network call. After the handshake it works as before. Every other tool, including runner list and detail and registration status, keeps working before the handshake.

## Consequences

Records 0176 to 0179 hold with no exception: nothing is probed before readiness. The startup slice's plan gains a pipe-based regression that sends an early explicit request and asserts zero launches. No transport-wide handshake enforcement is added.
