# 0032: ARB-fix reproduces dashboard bugs with Vitest

- **Source:** DR-008, question 4 (answered 4A, 2026-12-05)
- **Status:** Accepted
- **Applies to:** ARB-fix's reproduce-first check

## Decision

The check also accepts a dashboard test-file change with the dashboard gate failing on that test. It is built by hand as bootstrap library work with a cross-family review; then ARB-fix runs fix the three dashboard flakes.

## Consequences

Library work and tests before the flake fixes.
