# 0192: the shares file speaks for the owner

- **Source:** owner, DR-083 question 4 (A), 2026-12-24
- **Status:** Accepted

## Decision

The owner tells each orchestrator once, in its own session, that the shares file speaks for the owner. From then on each orchestrator reads its share from the file at every launch, and keeps the last share it read when the file is missing, unreadable or stale. Changes to floors or the ceiling still come from the owner and are booked; individual recomputations are not. The file stays on the host and is never published.
