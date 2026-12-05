# 0029: Local mode reads a bearer token, and the hold fences writes to the promotion's

- **Source:** DR-008, question 1 (answered 1A, 2026-12-05)
- **Status:** Accepted
- **Applies to:** the server hold's write fence

## Decision

A request with a valid bearer token carries that token's id; one without stays the local admin. While the hold is on, only the token named in the flag file may write workflows or libraries.

## Consequences

A small auth change, tested so local mode is otherwise unchanged.
