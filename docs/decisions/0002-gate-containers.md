# 0002: Branch builds and tests run in gate containers

- **Source:** DR-001, question 2 (answered 2A, 2026-12-02)
- **Status:** Accepted

## Context

Gate scripts build and test unmerged branch code. Running that on the server host, as the server's user, lets branch code read that user's logins and keys.

## Decision

`gates.sh` runs builds and tests in a throwaway container from the dev tools image: a snapshot of the pinned commit mounted, read-only dependency caches, no network, no credentials. Doer agents keep running in their harness sandbox on the host, as all pipelines do today; that residual risk is accepted and bounded by cross-family review, the tamper gate and the gate containers.

## Consequences

- Some gate latency; a dependency missing from the cache fails the gate instead of reaching the network.
- Moving doer agents into containers is a separate, later project.
