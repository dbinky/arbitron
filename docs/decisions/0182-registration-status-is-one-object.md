# 0182: the registration status is one object, on the list and in a not-found detail

- **Source:** owner, DR-079 question 2 (A), 2026-12-24
- **Status:** Accepted
- **Refines:** 0176

## Decision

The runner list (REST and MCP) carries `registration: {state: pending|ready|failing, lastError?, since}`. A detail read for the built-in runner while it has no row returns the existing not-found error with the same object attached. `lastError` is a sanitized message with no paths or secrets.
