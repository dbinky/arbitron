# 0056: Database path forms under the owner lock

- **Source:** the owner, 2026-12-09, on the plan critic's gap in DBLOCK-S1-owner (0052 did not say how startup treats paths that give one database two names)
- **Status:** Accepted
- **Applies to:** `ResolveDatabasePath` and `AcquireOwner` (DBLOCK-S1-owner)

## Decision

A database path that is a symlink, at any component, is followed: the lock and the database both use the real file, so such configs keep working. A database file with more than one hard link, and a SQLite connection string (`file:...` or a path containing `?`), are refused at startup with a message saying why: the lock cannot know every name of such a file.

## Consequences

Two spellings of one database get one lock whenever the filesystem can tell they are one file. A config using a connection string or a hard-linked database stops starting and must name the file directly.
