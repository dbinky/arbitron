# `arb` CLI — Design Phase 2: REST parity, version handshake, parity table

**Spec:** `docs/specs/2026-12-04-arb-cli-spec.md`
**Idea doc (context only):** `docs/ideas/arbitron-cli.md`
**Depends on:** Phase 1 (`adapter/apidto`, `adapter/apimap`, error classifier, `adapter/buildinfo`).
**Cross-phase decisions and package map:** see phase 1, §0.

## 1. Purpose and scope

Give every retained MCP capability a REST route, add the version handshake, and create the parity table and the tests that keep MCP, REST and (from phase 3) `arb` in step. This phase is **additive except for the three owner-approved pre-split repairs**: DEP-SECRET-OUTPUT redacts settings catalog credentials (task 3), DEP-TRIGGER-PRIORITY rejects invalid trigger priorities with 400 (task 15), and DEP-NOTIF-NO-IDENTITY makes identity-free notification reads fail closed (task 15). All other pre-existing requests keep their MCP/REST output; new optional pagination arguments select explicit windows without changing omitted-argument behavior. These resolved decisions need no new approval.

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
| `workflow_get` | `GET /workflows/{name}?result=json` retains the flat manifest plus current MCP `arrangement` summary; unqueried REST remains unchanged |
| `workflow_audit` | `GET /workflows/{name}/audit` |
| `workflow_group_get/_upsert/_delete` | `GET`/`PUT`/`DELETE /workflows/{name}/groups/{nodeId}` |
| `workflow_*_file` with `@lib` | Existing `/workflows/{name}/files...` routes accept the exact, case-sensitive name `@lib`, plus `?scope=private\|shared`, with MCP's rules: list returns both scopes; read is private-then-shared unless a scope is given; write and delete default to private; shared writes need an admin and are audited |
| `interactive_send_message` | `POST /instances/{id}/interact/messages` → **202** |
| `interactive_get_history` | `GET /instances/{id}/interact/history` |
| Interactive send completion (same capability) | `GET /instances/{id}/interact/turns/{turnId}`; receipt from the POST identifies the accepted turn |

**Canonical JSON seam:** keep legacy JSON manifest/status projections, raw file reads and 204 delete routes unchanged. Counterparts use the same method/path plus `result=json`; `workflow_get` retains the existing MCP arrangement summary while legacy REST returns only the manifest. A new shared `domain/layout.WorkflowReadService.Read` (task 8) owns authorized load, revision reload and safe unavailable fallback, with `apimap.WorkflowRead` producing the flat manifest plus summary. For exact-scope reads, task 8 adds `QueryService.WorkflowLayoutExact(ctx,scope,name)` using authorized `LoadExact` and an exact locked reload, so a private shadow cannot supply the shared arrangement. Its optional narrow `ExactWorkflowAccess` port leaves the old `WorkflowAccess` interface/fakes unchanged. Dashboard geometry remains outside this capability. Add canonical JSON counterparts where an existing route cannot satisfy the default JSON or secret-safe output contract, and record their paths once in the parity table. File reads return a JSON content value rather than raw bytes; empty mutation successes have a documented JSON result. MCP converges to these canonical results in phase 5. The harness must distinguish a legacy route from its canonical counterpart rather than pretending raw bytes are parsed JSON.

**Pagination seam:** add explicit `limit` and `offset` support for every listing capability that lacks it (workflow, connection, profile, catalog, users, tokens, file listings, traces, variable history and interventions included). The `@lib` listing applies one window independently to its sorted `private` and `shared` arrays and retains both keys; record lists are not exempt because they belong to one run. For effective explicit windows (`Window.Explicit`; zero-offset alone is a no-op), task 2 supplies shared `WindowNodeExecutions`, `WindowVariableSnapshots`, `WindowInterventions`, `WindowAuditEvents`, `WindowUsers`, `WindowTokens` and `WindowSchedules` helpers; notification SQL uses task-2 `ListFilters.StableOrder` before LIMIT/OFFSET. `User.CreatedAt` is populated from SQLite `users.created_at` with `json:"-"`, not an invented clock or new response field. Order by the documented primary order plus stable unique tie breakers; fixtures must assert a manually specified order and transport equality, not only slice each surface's own possibly incorrect list. Apply visibility before slicing, define stable ordering, preserve existing behavior when parameters are omitted, and use the same explicit request semantics on REST/MCP/CLI. Add the optional MCP schema arguments and parsers now so phase-2 explicit-window parity fixtures and the phase-3 argument checker can use them; leave old no-argument requests unchanged. The CLI issues one page only. This is DEP-PAGING; silently forwarding flags to an endpoint that ignores them is not support. Any incompatible default or authorization choice is escalated.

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

- **Remaining adapter-local administration.** Inventory shared query/filter logic and adapter-local authorization, including queue/Teams updates and REST dismissal filtering. **PLANNED DEPENDENCY DEP-PARITY — task 9:** shared authorized `SystemAdmin` and `InstanceListQuery` services, plus the production cap-store synchronization cycle, are explicitly produced in phase 2. Extract them without changing existing REST behavior; keep compatibility wrappers where MCP behavior must remain until phase 5. In particular, a raw `SettingsStore` or `QueueManager` call is not an authorization producer. Test that cap updates, conditional queue evaluation and post-update failures match the chosen canonical REST semantics after convergence.

MCP handlers are re-pointed at moved logic only where that preserves their pre-rollout behavior and output. Other re-pointing waits for phase 5; its required service producers must already be built by phase 2.

### 3.3 Conversation handler: accept-then-run

A new operation on `engine.ConversationHandler`:

1. **Accept (synchronous, within the request):** validate non-empty content, authorize via the existing `loadAndValidate` rules, claim the same per-instance turn guard as send/end/abandon, and revalidate under that guard. Existing errors include `instance.ErrNotFound`, `instance.ErrForbidden`, `instance.ErrNotInteractiveWait` and `instance.ErrInteractiveTurnInProgress`. Capture the exact node-execution/session identity and return a 202 receipt with `instanceId` and `turnId` only after acceptance is recorded.
2. **Run (detached):** the rest of the turn runs on a context that carries the caller's identity and instance scope from the request, but takes its cancellation from the **server-lifetime context**. A client disconnecting after the 202 does not cancel the turn; server shutdown does.
3. **On failure after acceptance,** the handler **publishes an `interactive.error` event on the event bus** for that instance. Its client-safe message uses the same mapping as `adapter/http/stream_handler.go:StreamHandler.routeInteractive`, with the correlated failure also stored in the turn result. This is required so a waiting `arb` (phase 4) and any dashboard viewer can see the failure.
4. Before publishing completion, store a result keyed by the accepted `turnId`: pending, completed reply, session-completion output, or a client-safe coded failure. An authorized GET of that receipt's result works even after `CurrentNodeID` advances and after a live event is missed. The completed result is the canonical JSON returned by waiting `arb` and synchronous MCP in phase 5. History is separately readable; it is not a reliable turn receipt.
5. The internal recorder returns `error`: a failed completion write must prevent a completion event or fabricated synchronous result. Failure notifications follow successful failure storage only. If storage remains unavailable, return/log the error, retain the pending row for restart recovery, and release the guard without claiming persistence. The turn guard is always released when the detached run ends. Synchronous `HandleMessage` retains its current interface for existing callers; factor a shared internal turn operation so phase-5 MCP can obtain the exact captured result before releasing the guard rather than rereading the current node.

**PLANNED DEPENDENCY DEP-INTERACTIVE — phase-2 tasks 10–12:** task 10 supplies the SQLite turn port/repository; task 11 supplies accept/capture/read/history and durable-before-notify semantics; task 12 supplies the real composition root, server lifetime, restart recovery and seven-day retention. Their explicit producers close this planning dependency; shipping still requires their red/green gates. Existing `LLMConversation`, `sessionExecution` and `persistTurn` are source material, not proof those missing operations exist. Do not substitute the latest assistant message or an uncorrelated event for the accepted turn's result.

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
- **Per-row fixture harness and guard.** For each non-exempt row, a fixture issues the same request to MCP and REST. Phase 2 captures both full responses and verifies key differences plus documented envelope/value changes against the compatibility file. Fixtures must include request defaults, explicit pagination, identities, redactions, empty results, raw-text and no-content legacy cases, both layout retries, and interactive acceptance versus completion. Requests that mutate state use equivalent independently seeded stacks, not sequential mutations of the same fixture. Only explicitly declared generated ID/timestamp paths and verified per-world entity aliases may normalize. Compare ordered arrays element-by-element with cardinality and compare values across independently seeded mutation stacks. Never union array keys, drop values outside a shared stack, broadly replace UUID/token-looking user data, or normalize away a substantive mismatch. A separately authored source-backed expected-difference table gates compatibility generation, including when the update flag is set. Error fixtures pin expected status/code; raw content and interactive replies have independent content/output assertions. Phase 5 reuses the harness for full canonical-result equality.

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
| Existing REST methods, paths, defaults and response kinds | `adapter/http/server.go:NewRouterFromDeps`; handler producers inventoried in phase 1 §5. **PLANNED DEPENDENCY DEP-SHARED:** phase-1 tasks 1–6 supply build metadata, DTO/mapping/error producers and their composition tests |
| Connection metadata and mutation results | `domain/provider/connection_service.go:ConnectionService.List`, `Get`, `Create`, `UpdatePatch`, `Delete`; secret input comes from the request and is sealed there, never projected |
| Discovered connection models | `domain/provider/model_discovery.go:ModelDiscoveryService.Discover` |
| Profiles, effective axes, capabilities | `domain/provider/profile_service.go:ProfileService.List`, `Get`, `Create`, `UpdatePatch`, `Delete`, `Capabilities` |
| Catalog list and refresh report | `domain/modelcatalog/admin.go:AdminService.List`, `RefreshNow`; existing instance `cmd/arbitron/main.go:domainStack.mcpDeps` uses `ds.modelRefresh.admin` |
| Identity policy | `domain/modelidentity/policy_service.go:PolicyService.Get`, `Update` |
| Retained workflow arrangement read | **PLANNED DEPENDENCY DEP-RETAINED-LAYOUT-READ — task 8:** `domain/layout.WorkflowReadService.Read` uses authorized `workflow.Service.Load/LoadExact` plus existing `layout.QueryService.WorkflowLayout`/task-8 `WorkflowLayoutExact`; `apimap.WorkflowRead` preserves current `adapter/mcp/tools_layout.go:workflowWithArrangement`/`arrangementSummary` semantics. `domainStack.workflowRead` → `httpDeps.WorkflowRead`, then phase-5 `mcpDeps.WorkflowRead`, both use one instance. Task 13 binds `?result=json`; task 15 verifies canonical and legacy JSON separately. |
| Workflow lifecycle | `domain/workflow/rename.go:Service.Rename`; `domain/workflow/delete.go:Service.Unpublish`; `domain/workflow/admin_ops.go:Service.Duplicate`, `Archive`, `Unarchive`, `TransferOwnership` |
| Workflow audit | `domain/audit/service.go:Service.ListByTarget`, including its existing operational admin gate |
| Workflow groups | `domain/workflow/group_ops.go:Service.GetGroup`, `UpsertGroup`, `DeleteGroup` |
| Library bytes, scope defaults, routing and authorization | `domain/workflow/library_service.go:Service.LibraryList`, `LibraryRead`, `LibraryWrite`, `LibraryDelete`, `libraryMutate`; `adapter/mcp/tools_library.go:routeLibrary`, `parseLibScope`, `libraryListHandler` |
| Interactive input, session history, reply and completion output | Request `content`; `domain/engine/conversation.go:conversationHandler.HandleMessage`, `sessionExecution`, `handleNormalResponse`, `handleSessionCompletion`, `persistTurn`; `adapter/mcp/tools_interactive.go:interactiveGetHistoryHandler` currently reads the current node only |
| Caller visibility, permission to send, instance pin scope | `domain/engine/engine.go:Engine.GetInstance`; `domain/engine/authz.go:canView`, `canIntervene`; `domain/engine/conversation.go:conversationHandler.loadAndValidate`; `HandleMessage` calls `ContextWithInstanceID` |
| Existing live assistant/completion signals | `domain/engine/conversation.go:publishInteractiveMessage`, `conversationHandler.completeSession`, `completeGroupSession`; `domain/engine/ports.go:EventBus` |
| Detached cancellation source | `cmd/arbitron/main.go:runServe` → `cmd/arbitron/model_dependencies.go:domainStack.Start`. **PLANNED DEPENDENCY DEP-INTERACTIVE:** phase-2 tasks 10–12 implement §3.3 and wire the lifetime context, store, service and HTTP routes before phase 4 consumes them |
| Health version and minimum API version | Existing build literals `cmd/arbitron/version.go:version`, `commit`, `date`. **PLANNED DEPENDENCY DEP-PARITY:** task 1 supplies health DTO/version wiring, task 8 canonical aliases, and tasks 13–15 the registry/guard; phase-1 task 1 supplies build metadata |
| Turn receipt/result, service history read and detached failure event | **PLANNED DEPENDENCY DEP-INTERACTIVE:** task 10 persistent turn data → task 11 captured authorized result/history/failure → task 12 route and lifecycle wiring. The current-node history is never a turn-result producer |
| Explicit list windows and deterministic ordering | **PLANNED DEPENDENCY DEP-PAGING — task 2, extended by tasks 3–8:** `adapter/http/workflow_handler.go:WorkflowHandler.List` and several other retained list operations do not accept windows. Inventory each list, add shared semantics and parity fixtures; preserve omitted-argument behavior and escalate incompatible defaults |
| Workflow scan identity, including shared workflows shadowed by private names | `domain/workflow/service.go:Service.List` emits both scopes, but `Load` resolves private first. **PLANNED DEPENDENCY DEP-SCAN-SCOPE — task 8:** `LoadExact`, `ListFilesExact`, `ReadFileExact`, the scoped reader port/adapter and `httpDeps` wiring supply authorized exact reads; do not bypass authorization with repository reads or claim a full-server scan of other users' private files |
| Compatibility fields, semantic changes and persistent removed-tool names | Current MCP handlers, REST handlers and `adapter/mcp/tools_streaming.go:RegisterStreamingTools` are the raw evidence. **PLANNED DEPENDENCY DEP-CHECK-RULES:** task 13 supplies embedded historical/rule files and task 15 supplies per-row captures, source-backed difference expectations and stale-rule guard, including changed values/envelopes with unchanged keys |
| Shared admin authorization and update semantics | `adapter/http/server.go:SystemHandler.UpdateQueueConfig`, `UpdateTeamsConfig`; `adapter/mcp/tools_system.go:requireAdmin`, `systemUpdateQueueConfigHandler`, `systemUpdateTeamsConfigHandler`. **PLANNED DEPENDENCY DEP-PARITY — task 9:** `SystemAdmin`, `InstanceListQuery`, the shared queue cap synchronization producer and production-root wiring own these gates/logic; existing stores alone are not authorization services |
| Parity fixtures and composition wiring | `cmd/arbitron/started_domain_test.go:initStartedDomain`; `cmd/arbitron/main.go:domainStack.httpDeps`, `mcpDeps`; `adapter/mcp/parity_test.go` existing per-case tests. New table-driven harness is produced by tasks 13–15 (DEP-PARITY) |
| Token command scope and plaintext policy | **RESOLVED OWNER DECISION DEP-TOKEN-POLICY (2026-12-04):** permanent CLI exclusion (`CLIExclusion: "spec non-goal: token management"` on the three token rows, task 13); rows stay in MCP↔REST parity |

All existing operation inputs terminate at the producers above or phase 1 §5. Planned dependency labels name explicit producer tasks, their real composition root and tests; they are resolved for planning once those tasks define the complete path. Owner decisions below are resolved and binding; operator follow-up remains separate from implementation evidence.

**RESOLVED OWNER DECISION DEP-SECRET-OUTPUT (2026-12-04, option A):** phase-2 task 3 supplies credential-safe connection projections and redactor tests, and makes `apimap.SystemSettings` redact `catalogUrl` for `GET/PUT /system/settings` (and therefore the dashboard and phase-5 MCP). Credential-free URLs keep their bytes; `domain/settings.Service.Update` rejects a `catalogUrl` containing the redaction marker, and the dashboard re-sends `catalogUrl` only when edited. The change is listed in the release notes.

### Producer tasks fixed by the plans

- New `RouterDeps` fields, filled in `domainStack.httpDeps()`, for: `ds.profileSvc`, `ds.connSvc`, `ds.modelDiscovery`, `ds.IdentityPolicy`, the model catalog, `AuditSvc`, `ds.capabilityRules` if capabilities need it, the conversation handler (already a dependency of the stream handler), and the build-info version.
- Inject `ds.modelRefresh.admin` into both adapters: `mcpDeps()` already uses this shared instance; it does not construct a catalog. Do not create a second refresh coordinator.
- How `domainStack.Start(ctx)` hands the lifetime context to the conversation handler, and the refusal before `Start`.
- Final route paths, request-body field names and 202 response type (in `apidto`).
- Tasks 13–15 fix the embedded format, per-row fixtures, explicit expected changes, generated-value aliases, and strict comparison/guard contract.
- Which MCP handlers are re-pointed to moved service logic now, and which wait for phase 5 to keep output identical.

## 6. Integration seams

- **Extended:** `RouterDeps` and `NewRouterFromDeps` gain canonical JSON, history/result and exact-scope read operations; listings gain explicit windows. The conversation service gains accept-then-run, captured results and history. `domainStack.Start` supplies the lifetime context. These are the phase-2 DEP-PARITY, DEP-PAGING, DEP-SCAN-SCOPE and DEP-INTERACTIVE tasks.
- **Reused:** every service MCP already uses, the auth middleware, the error envelope (`WriteError`) and the event bus.
- **New:** `adapter/apiparity`, plus the parity and guard tests in `cmd/arbitron`.
- **Import-boundary test:** gains a row: `adapter/apiparity` imports nothing under `domain/` or `adapter/`.
- **Dashboard:** it calls none of the new routes, and existing routes preserve their behavior except for the three named owner-approved repairs; the Settings save rule changes with catalog redaction. The dashboard gate is still run.

## 7. Error handling

- All new routes report errors through the classifier, in the existing REST error envelope.
- Interactive send: an overlapping turn → 409 `CONFLICT`; a run the caller can't see or that doesn't exist → 404, with no hint of existence; a forbidden caller → 403; an instance not waiting on an interactive node → the classifier's mapping for `ErrNotInteractiveWait`, a rejected-input status.
- A failure after the 202 is stored as a correlated coded result and also published as `interactive.error`. A dropped bus notification does not lose a durably recorded failure. A storage failure propagates and suppresses unstored outcome events rather than inventing persistence; provider/storage errors are logged with safe identifiers and stable codes only, never raw credential-bearing error chains; pending rows are recovered on restart. The turn guard is released.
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

## 9. Resolved pre-split semantic gates and operator follow-up

Do not hide an outcome/permission difference in `changed_value`/`changed_envelope` rules. Task 15 implements the following resolved owner contracts before capturing/finalizing the compatibility rules and before the phase-4 split:

- **DEP-TRIGGER-PRIORITY — RESOLVED (owner decision 2026-12-04, option A):** an invalid trigger priority is a standard 400 `BAD_REQUEST` on every surface. Producer: task 15's pre-split section adds `domain/instance/priority.go:ValidatePriority`/`ErrInvalidPriority`, called by `domain/engine/engine.go:Engine.TriggerWithDepartment` and mapped by `apimap.Classify`. `adapter/mcp/tools_instance_test.go:TestInstanceTrigger/invalid_priority_value_returns_error` stays unchanged; `TestWorkflowHandler_Trigger` and the phase-1 trigger goldens (valid priorities only) stay unchanged.
- **DEP-NOTIF-NO-IDENTITY — RESOLVED (owner decision 2026-12-04, option A: fail closed everywhere):** task 15 adds `domain/notification/authz.go:OwnerScope` (admin → all, user → own, no identity → `uuid.Nil`), and REST `notifOwnerID` and MCP `mcpNotifOwnerID` delegate to it. Authorized test change: `adapter/http/notification_handler_test.go:TestNotificationHandler_OwnerScoping/no_identity_in_context_yields_nil_OwnerID_(local_mode)` is renamed `no_identity_in_context_fails_closed` and asserts `uuid.Nil`. Local mode is unaffected (the auth middleware always injects the local admin).
- **Rollout evidence (operator follow-up, owner decision DEP-ROLLOUT 2026-12-04):** phase-2 code/fixtures do not supply operator server inventories, deployed before/after reference checks, live credentials, or production fixtures. Those are operator follow-up recorded in phase 5 task 11's "Operator follow-up (not for implementation)" section; an offline fixture pass is not a substitute, and none of it is an implementation step.

DEP-RETAINED-LAYOUT-READ is resolved for planning by task 8's canonical read producer and task 13's binding. The existing MCP `TestWorkflowGet_*` arrangement and numeric-preservation tests remain unchanged.
