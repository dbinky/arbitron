# 0115: The ARB run cap stays at 6 until the CI move and the flake fixes land

- **Source:** DR-046, question 2 (answered 2A, 2026-12-15, given in the method session as "take the default for all open DRs" and relayed to the books)
- **Status:** Accepted
- **Applies to:** the standing cap of 6 ARB-* runs; decision 0008's semaphore

## Decision

The cap stays at 6. After 0114's move and the five logged flakes' test-defect fixes land, the orchestrator reads the gate waits recorded in each gate summary and raises the cap to 8 if they stay short, recording the change and its numbers in the books.

## Consequences

No speed-up today. The test semaphore stays at two.
