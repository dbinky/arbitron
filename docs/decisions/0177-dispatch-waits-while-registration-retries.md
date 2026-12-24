# 0177: a dispatch waits while registration retries

- **Source:** owner, DR-078 question 2 (A), 2026-12-24
- **Status:** Accepted
- **Applies to:** the runner dispatcher on the remote-runners branch

## Decision

When registration has failed and is retrying, a dispatch waits, as it waits for capacity, and is placed once registration succeeds. It fails through the existing dispatcher error path, closing the queued intent, only if registration fails permanently.
