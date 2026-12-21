# 0096: Changes to the gate scripts go through ARB-slice with the owner's approval

- **Source:** DR-036, question 2 (answered 2A, 2026-12-15)
- **Status:** Accepted
- **Amended by:** 0108: the owner approves no merges, including shared-library changes; the orchestrator merges once gates pass, cross-family judges approve and CI is green.
- **Amended by:** 0147 (DR-068 question 1, answered 1A): one live-copy change happens outside the mirror and promotion. Before the slices carrying the dev seccomp profile land, the orchestrator copies `deploy/dev/seccomp-dev.json` byte for byte into the live gate library as `gate-seccomp.json` and adds the one flag that passes it (`--security-opt seccomp=...`) to the live `gate-container.sh`, with a cross-family review of that change and a gate-container smoke run. The manifest-append slice and the gates slice (0133, 0144) then land through ARB-slice as normal, and the live library is synced from main once the gates slice merges.
- **Applies to:** scripts/arb/lib and @lib/arb

## Decision

A change to the gate scripts is an ordinary ARB-slice. Its gates run from the trusted copy on the target, never from the run's branch, so a change does not judge itself. Shared-library changes are an approval area: the owner approves before merge. Live copies change only through the mirror and promotion, with the one exception 0147 records: the live gate takes the dev seccomp profile and the flag that passes it before the slice that brings them to main merges.

## Consequences

A slice per gate change; the owner's approval of each merge is superseded by 0108: the orchestrator merges once gates pass, cross-family judges approve and CI is green, and the gates still run from the trusted copy on the target. One approved exception (decision 0120, DR-049 answer 1A): 0116's gate change lands as one final hand-built bootstrap pull request; after that pull request merges and its changes are synced to the live shared library (@lib/arb), every gate-script change goes through ARB-slice.

The live-copy exception in 0147 is a one-time one. Without it, every script slice fails its scripts gate on the sandbox suites, including the slice that brings the profile to main, so the profile could never be judged by a gate that runs under it. The live gate differs from main by that one flag and one copied, already-reviewed file until the gates slice merges and the library is synced from main again; from then on live copies change only through the mirror and promotion.
