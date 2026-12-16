# 0089: Test-defect mode does not isolate its own judges

- **Source:** DR-033, question 1 (answered 1A, 2026-12-15)
- **Status:** Accepted
- **Applies to:** decision 0066 (ARB-fix test-defect mode)

## Decision

The 0066 build drops what it added to protect its judges (the workspace guard and prompts pointing at a diff outside the workspace); its judges read the change as every ARB-fix judge does, until [0014](0014-judges-start-in-a-prepared-directory.md) is built. Its own checks stay: the bound test file, 20 runs at base and head, the trusted red and kept records, finalize bound to the approved commit. The remaining 0066 findings (a plan’s own `_dup` key clearing the duplicate-root warning; the tamper gate treating the bound file as a prefix; the bare-word check accepting `truet`) are fixed, then one review of that scope.

## Consequences

Test-defect judges are no better and no worse protected than every other ARB judge.
