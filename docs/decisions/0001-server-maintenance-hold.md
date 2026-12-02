# 0001: The server enforces the maintenance hold

- **Source:** DR-001, question 1 (answered 1A, 2026-12-02)
- **Status:** Accepted

## Context

Pausing running instances during a prod promotion frees queue capacity, so queued runs, schedules, webhooks and direct triggers could start new work mid-promotion. The maintenance flag file bound only cooperating orchestrator sessions; the server ignored it.

## Decision

The server honours the maintenance flag file (an opt-in config path). While it exists the queue starts nothing, schedules and webhooks enqueue only, and triggers queue instead of running. An explicit resume is the one exception. The hold also fences workflow and library writes to the promotion's own token. It is built during bootstrap; the first promotion installs it, using the promotion script's pause sweep one last time.

## Consequences

- A small product change (queue, scheduler, trigger path, write fence) with tests, before the first promotion. It is built by an ARB run, not by hand.
- The flag is on disk, so the hold survives the restart during a swap.
- Rollback of workflow and library changes is safe because no other writer can act while the hold is on.
