# `arb` CLI — Design Phase 2: REST parity, version handshake, parity table

**Spec:** `docs/specs/2026-12-04-arb-cli-spec.md`
**Idea doc (context only):** `docs/ideas/arbitron-cli.md`
**Depends on:** Phase 1 (`adapter/apidto`, `adapter/apimap`, error classifier, `adapter/buildinfo`).
**Cross-phase decisions and package map:** see phase 1, §0.

## 1. Purpose and scope

Give every retained MCP capability a REST route, add the version handshake, and create the parity table and the tests that keep MCP, REST and (from phase 3) `arb` in step. This phase is **additive**. Pre-existing requests keep their MCP/REST output; new optional pagination arguments select explicit windows without changing omitted-argument behavior.

In scope:

- New REST routes for every MCP tool that has none, including `@lib` support and additive canonical JSON alternatives for legacy raw-file and no-content responses. Existing browser routes retain their wire behavior.
- Moving logic that a REST route would also need out of adapters into shared services, including service-authorized exact-scope reads for the rollout checker (DEP-SCAN-SCOPE).
- A new conversation-handler operation that accepts an interactive message and runs the turn detached from the request.
- `/health` reports `version` and `apiVersion`.
- `adapter/apiparity`: the parity table and the committed key-difference file.
- The parity test (MCP ↔ REST) and the key-difference guard test.

Out of scope for this phase:

- Changing output for pre-existing MCP requests, removing subscribe tools, or changing MCP error text and the `interactive_send_message` reply. Those changes wait for phase 5. Optional list-window arguments are additive in this phase.
- Any `arb` code. That is phases 3 and 4.
- New domain capabilities. Each route calls an existing service method or shared logic extracted from adapters; the new transport bookkeeping for interactive acceptance/results is explicitly tracked below.

## 2. Existing architecture this phase extends

- REST routes are registered in `adapter/http/server.go` (`NewRouterFromDeps`, under `/api/v1`), with dependencies in `RouterDeps`. The composition root builds them in `cmd/arbitron/main.go` with `domainStack.httpDeps()`.
- MCP tools are registered in `adapter/mcp/tools_*.go`, with dependencies in `adapter/mcp/deps.go`, built by `domainStack.mcpDeps()` (`main.go:430`).
- There are 84 production MCP tools in the current registration declarations; `echo` and `held` exist only in tests. Four are subscribe tools (`instance_subscribe`, `instance_unsubscribe`, `system_subscribe`, `system_unsubscribe`), backed by `adapter/mcp/subscriptions.go`. That leaves 80 retained tools, including `interactive_abandon_session` and `workflow_set_visibility`. Counts are observations, never hard-coded coverage limits: enumerate `RegisterAllTools` with all production dependencies enabled.
- Tools with no REST route today: connection list, get, create, update, delete and models; profile list, get, create, update and delete; provider capabilities; model catalog list and refresh; model identity policy get and update; workflow rename, duplicate, unpublish, archive, unarchive, transfer ownership, audit, and group get, upsert and delete; `@lib` use of the workflow file tools; interactive send message and get history.
- `@lib` routing and scope rules live in the MCP adapter (`adapter/mcp/tools_library.go`: `routeLibrary`, `parseLibScope`) over `workflow.Service.LibraryList/LibraryRead/LibraryWrite/LibraryDelete` (`domain/workflow/library_service.go`).
- MCP handlers contain transport-local logic that must be checked before sharing:
  - `workflow_audit` repeats an admin check in the handler, but `domain/audit/service.go:Service.ListByTarget` already enforces it. Reuse that service gate; do not invent a missing audit service.
  - `interactive_get_history` reads the instance and node-execution repositories directly (`adapter/mcp/tools_interactive.go:112-140`).
  - Queue/Teams mutation authorization is adapter-local (`adapter/mcp/tools_system.go:requireAdmin`, `adapter/http/server.go:SystemHandler.UpdateQueueConfig`, `UpdateTeamsConfig`); `SettingsStore` is a synchronized store, not an authorization service. Queue updates also differ in evaluation failure behavior: REST evaluates asynchronously, while MCP currently may report failure after updating caps.
- `engine.ConversationHandler.HandleMessage` (`domain/engine/conversation.go:221`) is synchronous. It checks access, claims the per-instance turn guard, runs the whole turn, then returns. Failures reach only the caller. The websocket path reports them only to the sending socket (`adapter/http/stream_handler.go:routeInteractive`, `writeInteractiveError`), and nothing is published on the event bus.
- `adapter/http/workflow_handler.go:WorkflowHandler.ReadFile` returns `application/octet-stream`; several delete routes return 204. These are not canonical JSON producers. `WorkflowHandler.List` returns the full visible list and currently ignores `limit` and `offset`.
- A server-lifetime context exists: `runServe`'s `ctx` (`cmd/arbitron/main.go`) is passed to `domainStack.Start(ctx)` (`cmd/arbitron/model_dependencies.go:31`).
- `/api/v1/health` returns `{"status":"ok"}` from an inline handler in `server.go`.
- `adapter/mcp/parity_test.go` has hand-written per-case parity tests. There is no parity table.

## 3. Components

### 3.1 New REST routes (`adapter/http`)

The §6.2 paths in the idea doc are context; the spec and verified routes are authoritative. All paths below are relative to `/api/v1`. A path may differ only if the parity table records it, and no capability may be dropped.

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
| Interactive send completion (same capability) | `GET /instances/{id}/interact/turns/{turnId}`; receipt from the POST identifies the accepted turn |

**Canonical JSON seam:** keep legacy raw file reads and 204 delete routes unchanged. Add canonical JSON counterparts where an existing route cannot satisfy the default JSON or secret-safe output contract, and record their paths once in the parity table. File reads return a JSON content value rather than raw bytes; empty mutation successes have a documented JSON result. MCP converges to these canonical results in phase 5. The harness must distinguish a legacy route from its canonical counterpart rather than pretending raw bytes are parsed JSON.

**Pagination seam:** add explicit `limit` and `offset` support for every listing capability that lacks it (workflow, connection, profile, catalog, users, tokens and file listings included). Apply visibility before slicing, define stable ordering, preserve existing behavior when parameters are omitted, and use the same explicit request semantics on REST/MCP/CLI. Add the optional MCP schema arguments and parsers now so phase-2 explicit-window parity fixtures and the phase-3 argument checker can use them; leave old no-argument requests unchanged. The CLI issues one page only. This is DEP-PAGING; silently forwarding flags to an endpoint that ignores them is not support. Any incompatible default or authorization choice is escalated.

Each handler:

- calls the **same service method** its MCP tool calls (§5);
- leaves authorization to the service;
- returns `apidto` types built by `apimap`;
- reports errors through the phase-1 classifier.

Request bodies carry the same logical arguments as MCP, with explicit conversions for transport encodings (JSON-string variables and numeric strings, for example). Fields use camelCase; the plan fixes exact names. Do not require CLI flags to mirror wire encodings. For DEP-SCAN-SCOPE, use a distinct exact-workflow-scope selector on authorized canonical read operations; do not overload the library-only `scope` argument, which remains invalid on ordinary workflow file tools.

### 3.2 Logic moved out of MCP handlers into services

- **Audit admin check.** Reuse `domain/audit/service.go:Service.ListByTarget`, which already owns the operational admin gate. Preserve its nil-store behavior and the existing MCP guard during the additive phases; cover both explicitly.
- **Interactive history read.** The conversation handler gains a read operation that returns the current interactive conversation. It enforces `Engine.GetInstance` visibility (not found for a run the caller cannot see), then reads the correct session record, including parallel-group resolution sessions. Visibility includes public-run readers and permitted department peers; it is not simply an owner-only rule. The REST route uses it now; the MCP tool switches to it in phase 5.
- **`@lib` scope rules.** The rules for name routing and scope parsing (exact-match `@lib`, private or shared, defaults per operation) move out of `adapter/mcp/tools_library.go` into a place both adapters share. Authorization and auditing already live in `domain/workflow/library_service.go:Service.libraryMutate`. Preserve them. Reserved spellings such as `@LIB` are rejected, and `scope` on an ordinary workflow is rejected; do not treat either as an ordinary name.

- **Remaining adapter-local administration.** Inventory shared query/filter logic and adapter-local authorization, including queue/Teams updates and REST dismissal filtering. **UNRESOLVED DEPENDENCY DEP-PARITY:** shared authorized services for these operations do not exist. Extract them in phase 2 without changing existing REST behavior; keep compatibility wrappers where MCP behavior must remain until phase 5. In particular, a raw `SettingsStore` or `QueueManager` call is not an authorization producer. Test that cap updates, conditional queue evaluation and post-update failures match the chosen canonical REST semantics after convergence.

MCP handlers are re-pointed at moved logic only where that preserves their pre-rollout behavior and output. Other re-pointing waits for phase 5; its required service producers must already be built by phase 2.

### 3.3 Conversation handler: accept-then-run

A new operation on `engine.ConversationHandler`:

1. **Accept (synchronous, within the request):** validate non-empty content, authorize via the existing `loadAndValidate` rules, claim the same per-instance turn guard as send/end/abandon, and revalidate under that guard. Existing errors include `instance.ErrNotFound`, `instance.ErrForbidden`, `instance.ErrNotInteractiveWait` and `instance.ErrInteractiveTurnInProgress`. Capture the exact node-execution/session identity and return a 202 receipt with `instanceId` and `turnId` only after acceptance is recorded.
2. **Run (detached):** the rest of the turn runs on a context that carries the caller's identity and instance scope from the request, but takes its cancellation from the **server-lifetime context**. A client disconnecting after the 202 does not cancel the turn; server shutdown does.
3. **On failure after acceptance,** the handler **publishes an `interactive.error` event on the event bus** for that instance. Its client-safe message uses the same mapping as `adapter/http/stream_handler.go:StreamHandler.routeInteractive`, with the correlated failure also stored in the turn result. This is required so a waiting `arb` (phase 4) and any dashboard viewer can see the failure.
4. Before publishing completion or releasing the turn guard, store a result keyed by the accepted `turnId`: pending, completed reply, session-completion output, or a client-safe coded failure. An authorized GET of that receipt's result works even after `CurrentNodeID` advances and after a live event is missed. The completed result is the canonical JSON returned by waiting `arb` and synchronous MCP in phase 5. History is separately readable; it is not a reliable turn receipt.
5. The turn guard is always released when the detached run ends. Synchronous `HandleMessage` retains its current interface for existing callers; factor a shared internal turn operation so phase-5 MCP can obtain the exact captured result before releasing the guard rather than rereading the current node.

**UNRESOLVED DEPENDENCY DEP-INTERACTIVE (phase 2):** no accepted-turn receipt/result producer, result read, service history read, detached failure publisher or lifetime-context injection exists today. The plan must implement and test their storage, visibility, shutdown/restart outcome and retention contract. Existing `LLMConversation`, `sessionExecution` and `persistTurn` are source material, not proof those missing operations exist. Do not substitute the latest assistant message or an uncorrelated event for the accepted turn's result.

`HandleMessage` keeps its synchronous behaviour. The websocket `interactive.send` path and MCP continue to use it.

The server-lifetime context reaches the conversation handler when `domainStack.Start(ctx)` runs. Before `Start`, accept-then-run refuses with an unavailable error rather than running on a background context **(my call)**.

### 3.4 `/health` version handshake

`GET /api/v1/health` returns `status`, `version` (from `adapter/buildinfo`, passed in through `RouterDeps`) and `apiVersion`, an integer constant in `adapter/apidto` that starts at 1. The health response type lives in `apidto`. `apiVersion` is bumped only when REST changes incompatibly. Phase 5 changes MCP, not REST, so it does not bump it **(my call)**.

### 3.5 `adapter/apiparity` — the parity table

A dependency-free package, under the same import ban as `apidto`. It has one row per MCP tool:

- the tool name;
- the canonical REST operation bindings (method/path plus result kind), including acceptance and result-read bindings for a composite send, **or** an exemption with a mandatory reason;
- an optional note (for example "path differs from §6.2 because ...").

Initial contents:

- **80 retained-tool rows** in the current tree, derived from registrations, each with canonical REST operations. The `interactive_send_message` row describes acceptance and correlated completion, not equality between an acceptance receipt and an assistant reply.
- **4 temporary rows** for the subscribe tools, exempt with the reason "removed in phase 5". Phase 5 deletes them.
- **REST-only classifications**, each with a reason (these do not exempt a retained MCP capability): dashboard stats, graph state, the layout read views (the layout *retry* routes map to `workflow_layout_retry` and `instance_layout_retry`), dismissals and restore, `/me`, inbound webhooks, auth and device-flow routes, the two websockets, the health/discovery helper, legacy raw/no-content counterparts, and any REST-only schedule enable/disable aliases. The websockets are later mapped to `arb instance watch` and `arb system watch` rather than to tools.

Phase 3 adds the `arb` column by pointing command-table entries at these rows. Phase 2 creates no CLI data.

### 3.6 Compatibility-rule file (the key-difference file)

A committed data file inside `adapter/apiparity`, embedded so `arb` can read it in phase 4. For each tool, it records the JSON key paths MCP sends today that REST does not send for the same request. Examples are PascalCase domain keys such as `WorkflowName`, and settings keys such as `catalog_url` and `teams_webhook_url`. It additionally records removed or reshaped values/envelopes even when key names stay the same; raw MCP text and legacy raw REST bytes require explicit fixture normalization, not a JSON parse assertion. It is the single source for:

- phase 4's reference check rules;
- phase 5's release-notes document.

The four removed tool names are stored in a separate embedded historical rule list, sourced from `adapter/mcp/tools_streaming.go:RegisterStreamingTools`. Active parity rows may be deleted in phase 5 without deleting checker rules. All planned phase-5 response/input changes must already be represented before the phase-4 rollout checker is frozen. If convergence reveals an unrepresented change later, update and redeploy the additive checker first and repeat the before checks; do not deploy a breaking change that the before checker could not detect.

### 3.7 Parity test and key-difference guard

Both live in the `cmd/arbitron` test package, and build the real stack the way `runServe` does: `initStartedDomain`, `NewRouterFromDeps(ds.httpDeps())`, and `NewServerWithDeps(..., ds.mcpDeps())`.

- **Parity test.** It enumerates the MCP tool list, the REST route table (chi's route walker) and, from phase 3, the `arb` command tree. It fails when:
  - a tool or route is missing from the table;
  - a row points at a tool or route that doesn't exist;
  - an exemption has no reason;
  - (phase 3 on) a non-exempt row has no command, or more than one.
- **Per-row fixture harness and guard.** For each non-exempt row, a fixture issues the same request to MCP and REST. Phase 2 captures both full responses and verifies key differences plus documented envelope/value changes against the compatibility file. Fixtures must include request defaults, explicit pagination, identities, redactions, empty results, raw-text and no-content legacy cases, both layout retries, and interactive acceptance versus completion. Requests that mutate state use equivalent independently seeded stacks, not sequential mutations of the same fixture. Only generated IDs/timestamps may use documented deterministic fixtures; never normalize away a substantive mismatch. Phase 5 reuses the harness for full canonical-result equality.

## 4. Data flow

```
REST parity route:
  request → handler → same service method as the MCP tool (authz in service)
          → apimap → apidto → WriteJSON        | error → classifier → WriteError

Interactive send:
  POST /instances/{id}/interact/messages
    → ConversationHandler accept (authz, state check, claim turn guard)
        ├─ refused → classifier (404 / 403 / 409 ...) → error response
        └─ accepted → 202 {accepted, instanceId, turnId}
              → detached run (caller identity + server-lifetime cancellation)
                  → store correlated result → bus notification → release turn guard

Health:
  GET /health → {status, version (buildinfo), apiVersion (apidto constant)}

Parity / key-difference guard (test-time):
  chi route walk + MCP tool list → apiparity table check
  isolated per-row fixtures → canonical/legacy results → compare keys + semantic changes to rules
```

## 5. Data Provenance

| Leaf input | Existing producer (`file:symbol`) or explicit dependency |
|---|---|
| Retained capability names and request schemas | `adapter/mcp/register.go:RegisterAllTools` → `Register*Tools` in `adapter/mcp/tools_*.go` (84 declarations, 4 slated for removal); optional dependencies must be enabled during enumeration |
| Existing REST methods, paths, defaults and response kinds | `adapter/http/server.go:NewRouterFromDeps`; handler producers inventoried in phase 1 §5. Phase-1 shared projections remain **UNRESOLVED DEPENDENCY DEP-SHARED** until implemented |
| Connection metadata and mutation results | `domain/provider/connection_service.go:ConnectionService.List`, `Get`, `Create`, `UpdatePatch`, `Delete`; secret input comes from the request and is sealed there, never projected |
| Discovered connection models | `domain/provider/model_discovery.go:ModelDiscoveryService.Discover` |
| Profiles, effective axes, capabilities | `domain/provider/profile_service.go:ProfileService.List`, `Get`, `Create`, `UpdatePatch`, `Delete`, `Capabilities` |
| Catalog list and refresh report | `domain/modelcatalog/admin.go:AdminService.List`, `RefreshNow`; existing instance `cmd/arbitron/main.go:domainStack.mcpDeps` uses `ds.modelRefresh.admin` |
| Identity policy | `domain/modelidentity/policy_service.go:PolicyService.Get`, `Update` |
| Workflow lifecycle | `domain/workflow/rename.go:Service.Rename`; `domain/workflow/delete.go:Service.Unpublish`; `domain/workflow/admin_ops.go:Service.Duplicate`, `Archive`, `Unarchive`, `TransferOwnership` |
| Workflow audit | `domain/audit/service.go:Service.ListByTarget`, including its existing operational admin gate |
| Workflow groups | `domain/workflow/group_ops.go:Service.GetGroup`, `UpsertGroup`, `DeleteGroup` |
| Library bytes, scope defaults, routing and authorization | `domain/workflow/library_service.go:Service.LibraryList`, `LibraryRead`, `LibraryWrite`, `LibraryDelete`, `libraryMutate`; `adapter/mcp/tools_library.go:routeLibrary`, `parseLibScope`, `libraryListHandler` |
| Interactive input, session history, reply and completion output | Request `content`; `domain/engine/conversation.go:conversationHandler.HandleMessage`, `sessionExecution`, `handleNormalResponse`, `handleSessionCompletion`, `persistTurn`; `adapter/mcp/tools_interactive.go:interactiveGetHistoryHandler` currently reads the current node only |
| Caller visibility, permission to send, instance pin scope | `domain/engine/engine.go:Engine.GetInstance`; `domain/engine/authz.go:canView`, `canIntervene`; `domain/engine/conversation.go:conversationHandler.loadAndValidate`; `HandleMessage` calls `ContextWithInstanceID` |
| Existing live assistant/completion signals | `domain/engine/conversation.go:publishInteractiveMessage`, `conversationHandler.completeSession`, `completeGroupSession`; `domain/engine/ports.go:EventBus` |
| Detached cancellation source | `cmd/arbitron/main.go:runServe` → `cmd/arbitron/model_dependencies.go:domainStack.Start`. **UNRESOLVED DEPENDENCY DEP-INTERACTIVE:** no injection into the conversation handler or detached-turn/result operation exists; implement §3.3 before phase 4 relies on it |
| Health version and minimum API version | Existing build literals `cmd/arbitron/version.go:version`, `commit`, `date`. **UNRESOLVED DEPENDENCY DEP-PARITY (phase 2):** health DTO, `apiVersion` constant, RouterDeps version wiring, canonical JSON aliases and parity operation registry are new; DEP-SHARED supplies build metadata |
| Turn receipt/result, service history read and detached failure event | **UNRESOLVED DEPENDENCY DEP-INTERACTIVE (phase 2):** existing `HandleMessage` returns only `error`; live events have no accepted-turn correlation. Implement a captured, authorized result and replayable failure outcome, not a current-node history guess |
| Explicit list windows and deterministic ordering | **UNRESOLVED DEPENDENCY DEP-PAGING (phase 2):** `adapter/http/workflow_handler.go:WorkflowHandler.List` and several other retained list operations do not accept windows. Inventory each list, add shared semantics and parity fixtures; preserve omitted-argument behavior and escalate incompatible defaults |
| Workflow scan identity, including shared workflows shadowed by private names | `domain/workflow/service.go:Service.List` emits both scopes, but `Load` resolves private first. **UNRESOLVED DEPENDENCY DEP-SCAN-SCOPE (phase 2):** a service-authorized exact-scope list/read path is needed for a complete check; do not bypass authorization with repository reads or claim a full-server scan of other users' private files |
| Compatibility fields, semantic changes and persistent removed-tool names | Current MCP handlers, REST handlers and `adapter/mcp/tools_streaming.go:RegisterStreamingTools` are the raw evidence. **UNRESOLVED DEPENDENCY DEP-CHECK-RULES (phase 2):** no embedded rule files or per-row capture harness exist; build and verify them, including empty keys whose values or envelopes change |
| Shared admin authorization and update semantics | `adapter/http/server.go:SystemHandler.UpdateQueueConfig`, `UpdateTeamsConfig`; `adapter/mcp/tools_system.go:requireAdmin`, `systemUpdateQueueConfigHandler`, `systemUpdateTeamsConfigHandler`. **UNRESOLVED DEPENDENCY DEP-PARITY:** extract shared service gates/logic; the current stores/managers do not supply that authorization |
| Parity fixtures and composition wiring | `cmd/arbitron/started_domain_test.go:initStartedDomain`; `cmd/arbitron/main.go:domainStack.httpDeps`, `mcpDeps`; `adapter/mcp/parity_test.go` existing per-case tests. New table-driven harness is DEP-PARITY |
| Token command scope and plaintext policy | **UNRESOLVED DEPENDENCY DEP-TOKEN-POLICY:** phase 1 §5; owner decision required, not a silent exemption from coverage |

All existing operation inputs terminate at the producers above or phase 1 §5. The unresolved labels identify implementation tasks or owner escalation; none is resolved merely by a future-phase reference.

**UNRESOLVED DEPENDENCY DEP-SECRET-OUTPUT (phase 2):** phase 1 §5 identifies existing URL/metadata projections that may return embedded credentials. Safe-input flags and Teams URL redaction do not establish safe success output. Verify the canonical projections before claiming secret-safe REST/MCP/CLI parity.

### Deferred to plans

- New `RouterDeps` fields, filled in `domainStack.httpDeps()`, for: `ds.profileSvc`, `ds.connSvc`, `ds.modelDiscovery`, `ds.IdentityPolicy`, the model catalog, `AuditSvc`, `ds.capabilityRules` if capabilities need it, the conversation handler (already a dependency of the stream handler), and the build-info version.
- Inject `ds.modelRefresh.admin` into both adapters: `mcpDeps()` already uses this shared instance; it does not construct a catalog. Do not create a second refresh coordinator.
- How `domainStack.Start(ctx)` hands the lifetime context to the conversation handler, and the refusal before `Start`.
- Final route paths, request-body field names and 202 response type (in `apidto`).
- The on-disk format of the key-difference file, and the fixture for each parity row.
- Which MCP handlers are re-pointed to moved service logic now, and which wait for phase 5 to keep output identical.

## 6. Integration seams

- **Extended:** `RouterDeps` and `NewRouterFromDeps` gain canonical JSON, history/result and exact-scope read operations; listings gain explicit windows. The conversation service gains accept-then-run, captured results and history. `domainStack.Start` supplies the lifetime context. These are the phase-2 DEP-PARITY, DEP-PAGING, DEP-SCAN-SCOPE and DEP-INTERACTIVE tasks.
- **Reused:** every service MCP already uses, the auth middleware, the error envelope (`WriteError`) and the event bus.
- **New:** `adapter/apiparity`, plus the parity and guard tests in `cmd/arbitron`.
- **Import-boundary test:** gains a row: `adapter/apiparity` imports nothing under `domain/` or `adapter/`.
- **Dashboard:** it calls none of the new routes, and existing routes are unchanged. The dashboard gate is still run.

## 7. Error handling

- All new routes report errors through the classifier, in the existing REST error envelope.
- Interactive send: an overlapping turn → 409 `CONFLICT`; a run the caller can't see or that doesn't exist → 404, with no hint of existence; a forbidden caller → 403; an instance not waiting on an interactive node → the classifier's mapping for `ErrNotInteractiveWait`, a rejected-input status.
- A failure after the 202 is stored as a correlated coded result and also published as `interactive.error`. A dropped bus notification does not lose the failure. The turn guard is released.
- Server shutdown cancels detached turns still in progress through the injected lifetime context and records their outcome; DEP-INTERACTIVE must specify recovery for receipts still pending after a crash.
- `@lib`: a bad `scope` value → 400; a non-admin writing to shared → 403.
- Admin-only routes (audit, connection and profile mutation, identity policy update, catalog refresh) → 403 from the service.

## 8. Testing — STRICT TDD (all five categories required)

For every change, write the test first, observe the expected failure, implement minimally, and refactor green. Every new route gets handler tests with an **admin**, a **regular user who may act**, and a **regular user who may not**, with authorization asserted at the service.

- **Happy path:** every new route succeeds for an admin and returns the `apidto` shape. Interactive send returns 202, and the assistant `interactive.message` event follows on the bus. History returns the conversation. `/health` includes `version` and `apiVersion`. A `@lib` read returns the private copy before the shared one.
- **Success:** the parity test passes against the real composition. The key-difference guard passes for every row. Regular users succeed where MCP allows them. Existing REST goldens from phase 1 still pass for unchanged requests. Explicit limits/offsets slice visible results consistently on both transports, and exact-scope reads reach a shadowed shared workflow without bypassing service authorization.
- **Failure:** forbidden users are refused on admin-only routes on both surfaces. An overlapping send returns 409. A non-admin shared `@lib` write returns 403. Sending to an instance that isn't waiting is rejected. A caller rejected by `canView` gets 404 on history; public/department readers may read, but may send only when `canIntervene` permits them.
- **Error:** a provider failure after the 202 publishes `interactive.error` on the bus and releases the guard, and the next send is accepted. A service returning an unexpected error gives 500 `INTERNAL_ERROR`. Meta-tests prove the parity test fails for a missing row, a dangling row and an exemption without a reason. The guard fails when the key-difference file is stale.
- **Edge case:** a completed-turn result remains readable after the node advances, a group-resolution attempt changes, a later turn arrives, or the live event is lost; a recorded failure is observable after reconnect; shutdown/restart behavior is explicit. A client disconnecting after the 202 does not cancel the turn. Server shutdown cancels a detached turn cleanly and releases the guard. Accept-then-run before `Start` is refused. `@LIB` (wrong case) is rejected as reserved, and `scope` on an ordinary workflow is rejected. An unknown `scope` value is rejected. Workflow names and node ids needing URL escaping round-trip. `limit` and `offset` pass through unchanged.
