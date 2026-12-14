# 0071: A deleted default profile stays deleted

- **Source:** DR-023, question 4 (answered 4A, 2026-12-14)
- **Status:** Accepted
- **Applies to:** default profile seeding

## Decision

Defaults are seeded create-if-absent at start, per alias. When an adopter deletes a default, a per-alias marker records the deletion and the next start does not seed it again.

## Consequences

Per-alias seeding needs one marker per deleted alias, kept apart from today's once-per-database seed marker so the two mechanisms do not fight.
