# 0079: The owner announces the first promotion; the script waits for --announced

- **Source:** DR-026, question 1 (answered 1A, 2026-12-14: the owner took the recommended answer on every open request)
- **Status:** Accepted
- **Applies to:** promote-prod.sh, the first promotion

## Decision

Before its first pause, a first promotion writes the announcement of its unheld window to `notify.md` in its promotion directory, prints the file's path, and refuses to continue until it is rerun with `--announced`. The owner, who approves the build anyway, tells each orchestrator session.

## Consequences

One more manual step, on the first promotion only. Nothing new is built and no channel needs a secret. A later promotion can use another channel.
