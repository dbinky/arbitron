# 0183: the retry-after-restart fix is two dependent slices, store first

- **Source:** owner, DR-080 question 1 (A), 2026-12-24
- **Status:** Accepted

## Decision

Slice 1 (the store) adds the migration and the store methods in adapter/sqlite only, proved by store contract tests. Slice 2 (the engine) depends on slice 1: it adds the engine port's new method signatures, and retry and recovery use the durable budget and derive attempts from the invocation, with the root test and the restart and same-second tests. The one-R3-area rule for slices is unchanged.

## Correction (2026-12-24)

As first booked, slice 1 also carried the engine port's new method signatures. Those live in domain/engine, a second R3 area, so slice 1 could not pass the one-area rule that option A was chosen to keep; its plan run halted on exactly that. The port signatures move to slice 2. The owner's choice (two dependent slices, store first, rule unchanged) stands.
