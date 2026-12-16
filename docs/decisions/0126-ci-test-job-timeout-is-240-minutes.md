# 0126: the CI test job's timeout is 240 minutes

- **Source:** the orchestrator, 2026-12-16, under the owner's standing authority over PR flow (0108's merge authority, widened by the owner the same day to managing the PR and CI queue).
- **Status:** Accepted
- **Applies to:** .github/workflows/layout.yml's test job; 0114, 0125

## Decision

The test job's timeout rises from 120 to 240 minutes, as a hand-built bootstrap PR reviewed by another model family. Every code PR's test job had been cancelled at 120 minutes since 2026-12-15 with no test failure: setup takes about two minutes, and the serial `make test-gate` step runs on self-hosted runners that share a heavily loaded host. 0125 rules out GitHub-hosted runners, and the planned CI-S1 slice could not pass CI itself, so the queue was deadlocked.

## Consequences

- A hung step can now hold a runner for up to four hours; Go's per-binary timeouts and cancel-in-progress limit this.
- CI-S1 is rewritten for 0125: it shortens the local test job (parallel make, skipping the suite on docs-only pushes to main) rather than moving it.
