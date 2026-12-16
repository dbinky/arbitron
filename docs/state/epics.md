# Epics

## remote-runners

Epic branch: `dev-remote-runners-2026-11-19-57bc840c`. Plan: design §14.

| Slice | Status | Evidence |
|---|---|---|
| Settle the Phase 4 gaps | Decided (DR-002, records 0005–0007); docs update queued for `ARB-docfix` | [DR-002](../decision-requests/DR-002-arbitron-remote-runner-phase4-gaps.html) |
| Fix branch regressions, starting with automatic-restart | automatic-restart merged (#213, 2026-12-16); next: `TestPhase3E2E_RevokedKeyReleasesHomesAndRecoversSteps` now fails at the branch base though its baseline recorded a pass | [journal 2026-12-15](orchestrator/journal/2026-12-15.md) |
| Merge `main` in, Linux baseline, fixtures and gate wording | Not started | |
| `ARB-epic` re-cut and slices | Not started. #85 (the DR-007 state model) does not merge: 0051 chose commit per target and was never designed or built. Whether the epic waits for it: [DR-054](../decision-requests/DR-054-arbitron-epic-dispatcher-before-the-epic.html) | [journal 2026-12-15](orchestrator/journal/2026-12-15.md) |
