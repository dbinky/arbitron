# 0087: samples/ARB-* are generated from the export, with a drift test

- **Source:** DR-031, question 3 (answered 3A, 2026-12-15)
- **Status:** Accepted
- **Applies to:** samples/ARB-*, samples/_lib/arb; the export under docs/state/orchestrator/arbitron-export/

## Decision

A make target rewrites samples/ARB-* and samples/_lib/arb from the export plus the alias-to-role table; a drift test fails CI when they differ from the export as merged on main. The generator only reads the export.

## Consequences

The export stays the single source; the samples cannot drift from it unnoticed.
