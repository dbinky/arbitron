# 0127: fork PRs wait for a maintainer; the macOS installer test runs on the laptop

- **Source:** DR-053 (answered 1A and 2A, 2026-12-16, by the owner), with a note on question 2: the runner goes on the laptop; the laptop is not always available, so when its runner is missing the pipeline fails loudly and tells the orchestrator, who tells the owner what is blocked.
- **Status:** Accepted
- **Applies to:** 0125; .github/workflows/ (books, installers, layout); the self-hosted runners

## Decision

1. Pull requests from forks get no CI. A maintainer who has read the change pushes it to a branch in this repository, where CI runs on the local runners as usual. The GitHub-hosted fallbacks for forks are removed.
2. The installers workflow's macOS job runs on a self-hosted runner on the owner's laptop (Apple silicon, so it is also the ARM runner 0125 mentions). The runner is a native macOS service, not a Docker container: Docker on a Mac runs Linux, which cannot test a macOS install. When that runner is offline, a pre-check fails the job at once with a message naming the missing runner, instead of leaving it queued; the orchestrator relays that to the owner.

## Consequences

- Outside contributors see CI only after a maintainer takes their change in.
- The macOS job is only as available as the laptop. Its failure while the laptop is away is reported, not retried silently.
- The workflow changes land through an ARB run (R3).
