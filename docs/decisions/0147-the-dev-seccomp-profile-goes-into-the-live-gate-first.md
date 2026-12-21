# 0147: the dev seccomp profile goes into the live gate first

- **Source:** DR-068, question 1 (answered 1A, 2026-12-21, by the owner)
- **Status:** Accepted
- **Applies to:** 0133, 0144; the trusted gate library (gate-container.sh)

## Decision

The orchestrator copies `deploy/dev/seccomp-dev.json` byte for byte into the live gate library as `gate-seccomp.json` and adds the one flag that passes it (`--security-opt seccomp=...`) to the live `gate-container.sh`, with a cross-family review of that change and a gate-container smoke run. Then the manifest-append slice and the gates slice land through ARB-slice as normal; when the gates slice merges, the live library is synced from main again.

## Consequences

- For a short time the live gate differs from main by one flag and one copied, already-reviewed file.
- Script slices stop failing their scripts gate on the sandbox suites.
