# 0200: the retry store slice covers a shared migrated test template

- **Source:** DR-088, answered 1A by default at 2026-12-26 18:00 UTC
- **Status:** Accepted; confirmed by the owner on 2026-12-27

## Decision

The remote-runners retry store slice's plan is widened to cover a shared migrated template for the SQLite package's tests: the real migrations run once per test binary, and each test works on a private copy of that database. A test proves every copy is fully migrated and independent. The slice is then reviewed again with the template in. Every gate is kept; no gate's time limit changes.

## Consequences

Migration 051 had pushed the package's tests past the race gate's time limit, because every test migrated its own database. The template changes how tests set up their database, never what a test asserts. Later slices that add migrations to the package inherit the faster setup.
