# 0003: Orphaned processes are reported, never killed automatically

- **Source:** DR-001, question 3 (answered 3A, 2026-12-02)
- **Status:** Accepted

## Context

Cancelling a run does not kill its processes, and nothing ties a process to one run: subprocesses are not tagged with their instance, and a working directory or parent process is not proof.

## Decision

The watch reports orphan candidates in the journal and never kills. The orchestrator kills one only after checking it by hand (confirmed ownership, unchanged PID and start time). A later slice tags each subprocess with its instance and node; reaping by tag then becomes automatic.

## Consequences

- An orphan lives until someone looks, at most the watch's period.
- Related defect, found 2026-12-02: when only the server process dies, script subprocesses survive and can duplicate a step after recovery and retry. Fixing it is product work for an ARB run.
