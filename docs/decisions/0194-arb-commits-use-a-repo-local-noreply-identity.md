# 0194: ARB commits use a repo-local noreply identity; main is not rewritten

- **Source:** owner, 2026-12-24
- **Status:** Accepted

## Decision

ARB work trees, and the orchestrator's own clones of this repository, commit with a repo-local GitHub noreply identity instead of the host's global git identity, which other projects on the host share. The identity is kept on the host, in the trusted root, and `init.sh` sets it on each run's clone, so the public scripts name no account. Squash merges use an explicit subject and an empty body, so GitHub adds no co-author trailer. Main's existing history is not rewritten.
