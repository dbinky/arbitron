# 0179: HTTP readiness releases the shared runner workers

- **Source:** owner, DR-078 question 4 (A), 2026-12-24
- **Status:** Accepted
- **Applies to:** `serve --mcp-stdio` on the remote-runners branch

## Decision

In `serve --mcp-stdio`, the shared inventory and health workers start once the HTTP server is ready, whether or not a stdio client ever completes its handshake.
