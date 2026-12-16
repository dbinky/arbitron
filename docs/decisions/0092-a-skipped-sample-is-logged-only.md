# 0092: A skipped sample is reported in the log only

- **Source:** DR-034, question 2 (answered 2A, 2026-12-15)
- **Status:** Accepted
- **Applies to:** the boot seeder for bundled samples

## Decision

Each boot logs one info line per skipped sample, naming it and the scope that holds the name. Nothing else reports it.

## Consequences

An operator who does not read the log does not learn that a bundled workflow is shadowed.
