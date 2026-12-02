# 0007: Closing a resolution always discards its unapplied result

- **Source:** DR-002, question 3 (answered 3A, 2026-12-02)
- **Status:** Accepted
- **Applies to:** remote runners, Phase 4 Task 11

## Context

A resolution turn can commit and then crash before its result is copied into the shared staging area. The plan both promised a retry on restart and dropped the result if the attempt was closed or replaced first; and a close that failed as busy was never retried.

## Decision

Once a resolution attempt is closed, nothing more is copied in from it. The close is made crash-safe: it is retried until it holds, including when the session is already ended. Any discarded committed result is recorded as a visible event. A normal end closes the resolution's resource after its result is applied, and private resource copies are cleaned up after close.

## Consequences

In the rare crash-then-replace case the resolution is redone. No result is ever copied in from a superseded attempt.
