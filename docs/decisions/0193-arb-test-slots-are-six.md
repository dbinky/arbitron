# 0193: ARB's test-gate slots go from 5 to 6

- **Source:** owner, 2026-12-24
- **Status:** Accepted

## Decision

The test-gate semaphore that ARB's gates share (`ARB_TEST_SEM_LIMIT`, set on the gate nodes of ARB-fix, ARB-slice, ARB-review and ARB-gate-smoke) goes from 5 to 6, as a temperature test. Runs already in flight keep the limit they started with; new runs use 6.

## Consequences

All four orchestrators measured test-gate capacity, not the run cap, as their bottleneck (2026-12-24): 12 to 25% of ARB gate time was spent waiting for a slot. The run-shares allocator lowers the run total if the hour's median temperature exceeds 90 °C (0191); if the machine runs hot at 6, the slots go back to 5.
