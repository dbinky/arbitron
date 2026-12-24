# 0176: runner reads answer at once, with a registration status

- **Source:** owner, DR-078 question 1 (A), 2026-12-24
- **Status:** Accepted
- **Applies to:** runner list and detail, and explicit source probes, on the remote-runners branch

## Decision

Before the built-in runner's sources first register, and while registration retries after a failure, runner list and detail answer at once with what is known, which may be nothing. They also carry a registration status: `pending`, or `failing` with the last error. An explicit source probe works as it does today.
