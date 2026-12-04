# `arb` CLI — Design Phase 2: REST parity, version handshake, parity table

**Spec:** `docs/specs/2026-12-04-arb-cli-spec.md`
**Idea doc (context only):** `docs/ideas/arbitron-cli.md`
**Depends on:** Phase 1 (`adapter/apidto`, `adapter/apimap`, error classifier, `adapter/buildinfo`).
**Cross-phase decisions and package map:** see phase 1, §0.

## 1. Purpose and scope

Give every retained MCP capability a REST route, add the version handshake, and create the parity table and the tests that keep MCP, REST and (from phase 3) `arb` in step. This phase is **additive**. MCP output and existing REST output do not change.

In scope:

- New REST routes for every MCP tool that has none, including `@lib` support on the existing workflow file routes.
- Moving logic that a REST route would also need out of MCP handlers and into services.
- A new conversation-handler operation that accepts an interactive message and runs the turn detached from the request.
- `/health` reports `version` and `apiVersion`.
- `adapter/apiparity`: the parity table and the committed key-difference file.
- The parity test (MCP ↔ REST) and the key-difference guard test.

Out of scope for this phase:

- Changing MCP output, including the subscribe tools, MCP error text and the `interactive_send_message` reply. That is phase 5.
- Any `arb` code. That is phases 3 and 4.
- New domain capabilities. Each route calls a service method that exists today, or one that logic moved out of an MCP handler.

## 2. Existing architecture this phase extends

- REST routes are registered in `adapter/http/server.go` (`NewRouterFromDeps`, under `/api/v1`), with dependencies in `RouterDeps`. The composition root builds them in `cmd/arbitron/main.go` with `domainStack.httpDeps()`.
- MCP tools are registered in `adapter/mcp/tools_*.go`, with dependencies in `adapter/mcp/deps.go`, built by `domainStack.mcpDeps()` (`main.go:430`).
- There are 82 production MCP tools; `echo` and `held` exist only in tests. Four are subscribe tools (`instance_subscribe`, `instance_unsubscribe`, `system_subscribe`, `system_unsubscribe`), backed by `adapter/mcp/subscriptions.go`. That leaves 78 retained tools.
- Tools with no REST route today: connection list, get, create, update, delete and models; profile list, get, create, update and delete; provider capabilities; model catalog list and refresh; model identity policy get and update; workflow rename, duplicate, unpublish, archive, unarchive, transfer ownership, audit, and group get, upsert and delete; `@lib` use of the workflow file tools; interactive send message and get history.
- `@lib` routing and scope rules live in the MCP adapter (`adapter/mcp/tools_library.go`: `routeLibrary`, `parseLibScope`) over `workflow.Service.LibraryList/LibraryRead/LibraryWrite/LibraryDelete` (`domain/workflow/library_service.go`).
- Two MCP handlers hold logic a REST route would also need:
  - `workflow_audit` checks for an admin in the handler (`adapter/mcp/tools_workflow.go:894`).
  - `interactive_get_history` reads the instance and node-execution repositories directly (`adapter/mcp/tools_interactive.go:112-140`).
- `engine.ConversationHandler.HandleMessage` (`domain/engine/conversation.go:221`) is synchronous. It checks access, claims the per-instance turn guard, runs the whole turn, then returns. Failures reach only the caller. The websocket path reports them only to the sending socket (`adapter/http/stream_handler.go:routeInteractive`, `writeInteractiveError`), and nothing is published on the event bus.
- A server-lifetime context exists: `runServe`'s `ctx` (`cmd/arbitron/main.go`) is passed to `domainStack.Start(ctx)` (`cmd/arbitron/model_dependencies.go:31`).
- `/api/v1/health` returns `{"status":"ok"}` from an inline handler in `server.go`.
- `adapter/mcp/parity_test.go` has hand-written per-case parity tests. There is no parity table.

## 3. Components

### 3.1 New REST routes (`adapter/http`)

The §6.2 paths in the idea doc are the baseline. A path may differ only if the parity table records it, and no capability may be dropped.

| MCP tool(s) | REST route (baseline) |
|---|---|
| `connection_list/_get/_create/_update/_delete` | `GET /connections`, `GET /connections/{name}`, `POST /connections`, `PUT /connections/{name}`, `DELETE /connections/{name}` |
| `connection_models` | `GET /connections/{name}/models` |
| `profile_list/_get/_create/_update/_delete` | `GET /profiles`, `GET /profiles/{alias}`, `POST /profiles`, `PUT /profiles/{alias}`, `DELETE /profiles/{alias}` |
| `provider_capabilities` | `GET /providers/capabilities` |
| `model_catalog_list/_refresh` | `GET /model-catalog`, `POST /model-catalog/refresh` |
| `model_identity_policy_get/_update` | `GET /model-identity-policy`, `PUT /model-identity-policy` |
| `workflow_rename/_duplicate/_unpublish/_archive/_unarchive/_transfer_ownership` | `POST /workflows/{name}/rename`, `.../duplicate`, `.../unpublish`, `.../archive`, `.../unarchive`, `.../transfer` |
| `workflow_audit` | `GET /workflows/{name}/audit` |
| `workflow_group_get/_upsert/_delete` | `GET`/`PUT`/`DELETE /workflows/{name}/groups/{nodeId}` |
| `workflow_*_file` with `@lib` | Existing `/workflows/{name}/files...` routes accept the exact, case-sensitive name `@lib`, plus `?scope=private\|shared`, with MCP's rules: list returns both scopes; read is private-then-shared unless a scope is given; write and delete default to private; shared writes need an admin and are audited |
| `interactive_send_message` | `POST /instances/{id}/interact/messages` → **202** |
| `interactive_get_history` | `GET /instances/{id}/interact/history` |

Each handler:

- calls the **same service method** its MCP tool calls (§5);
- leaves authorization to the service;
- returns `apidto` types built by `apimap`;
- reports errors through the phase-1 classifier.

Request bodies for the new routes carry the same arguments as the MCP tool. They are named in camelCase, following REST convention; the plan fixes the exact names.

### 3.2 Logic moved out of MCP handlers into services

- **Audit admin check.** The admin-only rule for the workflow audit trail moves from the MCP handler into the service the route and tool both call. Both surfaces then get a forbidden error from the service.
- **Interactive history read.** The conversation handler gains a read operation that returns the current interactive conversation. It enforces `GetInstance` visibility (not found for a run the caller can't see), then reads the session record. The REST route uses it now; the MCP tool switches to it in phase 5.
- **`@lib` scope rules.** The rules for name routing and scope parsing (exact-match `@lib`, private or shared, defaults per operation) move out of `adapter/mcp/tools_library.go` into a place both adapters share. Authorization and auditing of shared writes are enforced in `workflow.Service`. Any part of that currently enforced only in the MCP handler moves into the service.

MCP handlers are re-pointed at the moved logic only where that leaves their output identical. Otherwise the re-pointing waits for phase 5.

### 3.3 Conversation handler: accept-then-run

A new operation on `engine.ConversationHandler`:

1. **Accept (synchronous, within the request):** the same access and state check `HandleMessage` performs first. It returns the existing errors: `instance.ErrNotFound`, `identity.ErrForbidden`, `instance.ErrNotInteractiveWait`, and `instance.ErrInteractiveTurnInProgress` when it fails to claim the per-instance turn guard.
2. **Run (detached):** the rest of the turn runs on a context that carries the caller's identity and instance scope from the request, but takes its cancellation from the **server-lifetime context**. A client disconnecting after the 202 does not cancel the turn; server shutdown does.
3. **On failure after acceptance,** the handler **publishes an `interactive.error` event on the event bus** for that instance. Its client-safe message uses the same mapping as `stream_handler.go:routeInteractive`. This is required so a waiting `arb` (phase 4) and any dashboard viewer can see the failure.
4. The turn guard is always released when the detached run ends.

`HandleMessage` keeps its synchronous behaviour. The websocket `interactive.send` path and MCP continue to use it.

The server-lifetime context reaches the conversation handler when `domainStack.Start(ctx)` runs. Before `Start`, accept-then-run refuses with an unavailable error rather than running on a background context **(my call)**.

### 3.4 `/health` version handshake

`GET /api/v1/health` returns `status`, `version` (from `adapter/buildinfo`, passed in through `RouterDeps`) and `apiVersion`, an integer constant in `adapter/apidto` that starts at 1. The health response type lives in `apidto`. `apiVersion` is bumped only when REST changes incompatibly. Phase 5 changes MCP, not REST, so it does not bump it **(my call)**.

### 3.5 `adapter/apiparity` — the parity table

A dependency-free package, under the same import ban as `apidto`. It has one row per MCP tool:

- the tool name;
- the REST method and path, **or** an exemption with a mandatory reason;
- an optional note (for example "path differs from §6.2 because ...").

Initial contents:

- **78 rows** for the retained tools, each with a REST route.
- **4 temporary rows** for the subscribe tools, exempt with the reason "removed in phase 5". Phase 5 deletes them.
- **REST-only exemptions**, each with a reason: dashboard stats, graph state, the layout read views (the layout *retry* routes map to `workflow_layout_retry` and `instance_layout_retry`), dismissals and restore, `/me`, inbound webhooks, auth and device-flow routes, and the two websockets. The websockets are later mapped to `arb instance watch` and `arb system watch` rather than to tools.

Phase 3 adds the `arb` column by pointing command-table entries at these rows. Phase 2 creates no CLI data.

### 3.6 Key-difference file

A committed data file inside `adapter/apiparity`, embedded so `arb` can read it in phase 4. For each tool, it records the JSON key paths MCP sends today that REST does not send for the same request. Examples are PascalCase domain keys such as `WorkflowName`, and settings keys such as `catalog_url` and `teams_webhook_url`. It is the single source for:

- phase 4's reference check rules;
- phase 5's release-notes document.

### 3.7 Parity test and key-difference guard

Both live in the `cmd/arbitron` test package, and build the real stack the way `runServe` does: `initStartedDomain`, `NewRouterFromDeps(ds.httpDeps())`, and `NewServerWithDeps(..., ds.mcpDeps())`.

- **Parity test.** It enumerates the MCP tool list, the REST route table (chi's route walker) and, from phase 3, the `arb` command tree. It fails when:
  - a tool or route is missing from the table;
  - a row points at a tool or route that doesn't exist;
  - an exemption has no reason;
  - (phase 3 on) a non-exempt row has no command, or more than one.
- **Per-row fixture harness and guard.** For each non-exempt row, a fixture issues the same request to MCP and REST. Phase 2 asserts that the set of keys MCP returns but REST doesn't **equals** the row's entry in the key-difference file. If either surface's shape changes without the file being updated, the test fails. Phase 5 reuses the same harness to assert full equality.

## 4. Data flow

```
REST parity route:
  request → handler → same service method as the MCP tool (authz in service)
          → apimap → apidto → WriteJSON        | error → classifier → WriteError

Interactive send:
  POST /instances/{id}/interact/messages
    → ConversationHandler accept (authz, state check, claim turn guard)
        ├─ refused → classifier (404 / 403 / 409 ...) → error response
        └─ accepted → 202 {accepted, instanceId}
              → detached run (caller identity + server-lifetime cancellation)
                  → bus: interactive.message (assistant) | interactive.ended | interactive.error
                  → release turn guard

Health:
  GET /health → {status, version (buildinfo), apiVersion (apidto constant)}

Parity / key-difference guard (test-time):
  chi route walk + MCP tool list → apiparity table check
  per-row fixture → MCP JSON keys − REST JSON keys → compare to committed file
```

## 5. Data Provenance

| Input | Producer that feeds it in production |
|---|---|
| Connection list/get/create/update/delete | `provider.ConnectionService` `List/Get/Create/UpdatePatch/Delete` (`ds.connSvc`, the value behind MCP's `ConnectionAdmin`) |
| Connection models | `ds.modelDiscovery` `Discover` (MCP's `ModelDiscovery`) |
| Profile list/get/create/update/delete, provider capabilities | `provider.ProfileService` `List/Get/Create/UpdatePatch/Delete/Capabilities` (`ds.profileSvc`, MCP's `ProfileAdmin`) |
| Model catalog list/refresh | `ModelCatalogAdmin` `List/RefreshNow`: the `modelCatalog` value currently built inside `domainStack.mcpDeps()` (`main.go:430-449`) |
| Model identity policy get/update | `modelidentity.PolicyService` `Get/Update` (`ds.IdentityPolicy`) |
| Workflow rename/duplicate/unpublish/archive/unarchive/transfer | `workflow.Service` `Rename/Duplicate/Unpublish/Archive/Unarchive/TransferOwnership` |
| Workflow audit | `audit.Service.ListByTarget` (`AuditSvc`), with the admin check moved into a service (§3.2) |
| Workflow groups | `workflow.Service` `GetGroup/UpsertGroup/DeleteGroup` |
| `@lib` list/read/write/delete | `workflow.Service` `LibraryList/LibraryRead/LibraryWrite/LibraryDelete` (`domain/workflow/library_service.go`) |
| Interactive send | `engine.ConversationHandler` new accept-then-run operation (§3.3), constructed at `main.go:1451` (`engine.NewConversationHandler`) |
| Interactive history | `engine.ConversationHandler` new history read (§3.2) over the instance and node-execution repositories it already holds |
| Server-lifetime context | `runServe` `ctx` → `domainStack.Start(ctx)` (`cmd/arbitron/model_dependencies.go:31`) |
| Caller identity in the detached turn | `domain/identity.FromContext` on the request context, as set by `adapter/http/auth_middleware.go` |
| `interactive.error` / reply events | Event bus `ds.bus` (`engine.EventBus`), as used by `conversation.go` `publishInteractiveMessage` and its `interactive.ended` publishing |
| Health `version` | `adapter/buildinfo` (phase 1) via a `RouterDeps` field |
| Health `apiVersion` | `adapter/apidto` constant (this phase) |
| Parity test inputs | `initStartedDomain`, `ds.httpDeps()`, `ds.mcpDeps()`, chi's `Walk`, the MCP server's registered tool list |

There are no unresolved dependencies.

### Deferred to plans

- New `RouterDeps` fields, filled in `domainStack.httpDeps()`, for: `ds.profileSvc`, `ds.connSvc`, `ds.modelDiscovery`, `ds.IdentityPolicy`, the model catalog, `AuditSvc`, `ds.capabilityRules` if capabilities need it, the conversation handler (already a dependency of the stream handler), and the build-info version.
- Factoring the model-catalog construction out of `mcpDeps()` so REST and MCP share **one** instance.
- How `domainStack.Start(ctx)` hands the lifetime context to the conversation handler, and the refusal before `Start`.
- Final route paths, request-body field names and 202 response type (in `apidto`).
- The on-disk format of the key-difference file, and the fixture for each parity row.
- Which MCP handlers are re-pointed to moved service logic now, and which wait for phase 5 to keep output identical.

## 6. Integration seams

- **Extended:** `RouterDeps` and `NewRouterFromDeps` gain the new routes. `engine.ConversationHandler` gains accept-then-run and a history read. `domainStack.Start` supplies the lifetime context.
- **Reused:** every service MCP already uses, the auth middleware, the error envelope (`WriteError`) and the event bus.
- **New:** `adapter/apiparity`, plus the parity and guard tests in `cmd/arbitron`.
- **Import-boundary test:** gains a row: `adapter/apiparity` imports nothing under `domain/` or `adapter/`.
- **Dashboard:** it calls none of the new routes, and existing routes are unchanged. The dashboard gate is still run.

## 7. Error handling

- All new routes report errors through the classifier, in the existing REST error envelope.
- Interactive send: an overlapping turn → 409 `CONFLICT`; a run the caller can't see or that doesn't exist → 404, with no hint of existence; a forbidden caller → 403; an instance not waiting on an interactive node → the classifier's mapping for `ErrNotInteractiveWait`, a rejected-input status.
- A failure after the 202 is reported as an `interactive.error` event on the bus, never silently dropped. The turn guard is released.
- Server shutdown cancels detached turns still in progress, as it cancels any request in progress today **(my call)**.
- `@lib`: a bad `scope` value → 400; a non-admin writing to shared → 403.
- Admin-only routes (audit, connection and profile mutation, identity policy update, catalog refresh) → 403 from the service.

## 8. Testing — STRICT TDD (all five categories required)

Every new route gets handler tests with an **admin**, a **regular user who may act**, and a **regular user who may not**, with authorization asserted at the service.

- **Happy path:** every new route succeeds for an admin and returns the `apidto` shape. Interactive send returns 202, and the assistant `interactive.message` event follows on the bus. History returns the conversation. `/health` includes `version` and `apiVersion`. A `@lib` read returns the private copy before the shared one.
- **Success:** the parity test passes against the real composition. The key-difference guard passes for every row. Regular users succeed where MCP allows them. Existing REST goldens from phase 1 still pass.
- **Failure:** forbidden users are refused on admin-only routes on both surfaces. An overlapping send returns 409. A non-admin shared `@lib` write returns 403. Sending to an instance that isn't waiting is rejected. A non-owner gets 404 on another user's instance history.
- **Error:** a provider failure after the 202 publishes `interactive.error` on the bus and releases the guard, and the next send is accepted. A service returning an unexpected error gives 500 `INTERNAL_ERROR`. Meta-tests prove the parity test fails for a missing row, a dangling row and an exemption without a reason. The guard fails when the key-difference file is stale.
- **Edge case:** a client disconnecting after the 202 does not cancel the turn. Server shutdown cancels a detached turn cleanly and releases the guard. Accept-then-run before `Start` is refused. `@LIB` (wrong case) is treated as an ordinary workflow name. An unknown `scope` value is rejected. Workflow names and node ids needing URL escaping round-trip. `limit` and `offset` pass through unchanged.
