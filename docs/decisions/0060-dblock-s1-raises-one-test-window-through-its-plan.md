# 0060: DBLOCK-S1 raises one test window through its plan

- **Source:** DR-016, question 1 (answered 1A, 2026-12-10)
- **Status:** Accepted
- **Applies to:** the DBLOCK-S1-owner slice plan, `cmd/arbitron/group_launch_failure_e2e_test.go`

## Decision

DBLOCK-S1's plan is revised with one step, `- [ ] ARB-ALLOW raise-timeout cmd/arbitron:TestGroupE2E_PostLaunchWriteFailureBlocksErrorBehaviorUntilRecovered`, and a task that raises that test's `require.Eventually` window from 5 s to 20 s, its sibling's value, keeping the immediate failure on a terminal parent. The revision passes slice-check, and the slice reruns through its gates.

## Consequences

The fix reaches main with the slice. The rule that prose authorizes nothing stands: the raise is allowed only by the approved plan step.
