# 0066: ARB-fix has a test-defect mode for flakes whose defect is in the test

- **Source:** DR-021, question 1 (answered 1A, 2026-12-14)
- **Status:** Accepted
- **Applies to:** ARB-fix, its plan frontmatter, the `@lib/arb` reproduction step, tamper gate and test gate

## Decision

A plan field marks an ARB-fix run as a test defect and names the test. The reproduce step adds nothing: a script runs the named test 20 times at the base, inside the gate's container and under its semaphore, and needs at least one failure, or the run stops saying the flake did not reproduce. The fix may change only that test's file; the tamper gate enforces it. The fix passes only when 20 runs at the head all pass, on top of the normal gates and the cross-family review.

## Consequences

The Go flakes on main (the layout retry test, the model-catalog selector test) get fixed through ARB, with evidence that each failed before and passes after. A flake rarer than about 1 in 20 may not reproduce, and the run stops rather than guessing. The mode is bootstrap library work, built by hand with bats tests and reviewed by another model family, before any flake goes through it.

## Carried out by

Plan `docs/plans/2026-12-14-arb-fix-test-defect-mode.md`; `slice-check.sh` (the `test_defect` field and its bound `test_file`), `gates.sh --repeat`, `repro-check.sh` and `tamper-gate.sh` in `scripts/arb/lib/`; the ARB-fix workflow and its fix and review prompts.
