# `arb` CLI — Design Phase 1: Shared response shapes (no wire change)

**Spec:** `docs/specs/2026-12-04-arb-cli-spec.md`
**Idea doc (context only):** `docs/ideas/arbitron-cli.md`
**Phase set:** 1 Shared response shapes · 2 REST parity, version handshake, parity table · 3 `arb` core · 4 Watch, interactive, reference check, distribution, docs · 5 MCP convergence and rollout.

## 0. Decisions that span all five phases

These cross-phase decisions follow the spec and the repository checks recorded below; they apply to every phase doc.

| Decision | Outcome |
|---|---|
| Phase order | Five phases, built **in order on one branch, delivered through two sequential PRs**. Phases 1–4 preserve existing clients except the owner-approved pre-split repairs `DEP-SECRET-OUTPUT`, `DEP-TRIGGER-PRIORITY`, and `DEP-NOTIF-NO-IDENTITY` recorded in the plan README; each leaves the branch green and deployable on its own. Apart from those approved repairs, every breaking MCP response change lives in phase 5, and every phase-5 commit comes after every phase 1–4 commit, so the branch can be merged in two steps (see phase 5, "Split point and gate"). |
| Shared shapes | Response types are split from mapping code. A types-only package (`adapter/apidto`) is imported by the server and by `arb`. A mapping package (`adapter/apimap`) is server-only. |
| CLI output | Canonical parity routes return JSON. `arb` preserves that JSON value: re-indented (not decoded and re-encoded) on a terminal and compacted without changing values when redirected. Legacy raw-file and no-content REST routes remain available; phase 2 supplies additive JSON routes where needed. It decodes typed fields only where it needs them. |
| Errors | "Same answers" covers successful results. Failures carry the same stable REST error code on both surfaces; message text may differ. One shared classifier maps domain errors to an HTTP status and a code. |
| Version | Build metadata moves out of `cmd/arbitron` variables into a small shared build-info package that both binaries read. ldflags still set it. |
| Interactive send | REST accepts with a 202 turn receipt and runs on the server-lifetime context. Waiting CLI and phase-5 synchronous MCP return the same captured completed-turn JSON; history remains a separate capability. Phase 2 tasks 10–12 produce DEP-INTERACTIVE with durable storage and composition-root wiring. |
| Command definitions | One declarative command table, run by a generic runner, is the single source for the Cobra tree, help, `arb commands --json` and the parity test's `arb` column. |
| Parity table | One dependency-free parity table (phase 2). The command table points into it by tool name. Each REST method and path is recorded once, including acceptance and completed-result operations for interactive send. Historical removal rules live separately from active rows. |
| Obsolete-field list | A committed compatibility-rule file records removed/renamed key paths and semantic changes, kept honest by phase 2's fixtures and frozen before phase 5. Removed-tool names remain embedded after their active parity rows are deleted. |

### Package map (shared across phases)

| Unit | Single job | May import | Introduced |
|---|---|---|---|
| `adapter/apidto` | Response types only. Holds its own copies of any domain type a response embeds (for example a copy of `layout.View`). Later also the health response type and the API version constant. | Standard library only. **Nothing under `domain/` or `adapter/`.** | Phase 1 |
| `adapter/apimap` | Mapping from domain values to `apidto` types. Holds the redaction rules and the error classifier. | `domain/...`, `adapter/apidto` | Phase 1 |
| `adapter/buildinfo` | Version, commit and build date, stamped by ldflags. | Standard library only | Phase 1 |
| `adapter/apiparity` | Active operation registry and embedded compatibility rules, including the persistent historical removed-tool list. | Standard library only. Nothing under `domain/` or `adapter/`. | Phase 2 |
| `adapter/restclient` | HTTP and websocket client for the REST API. | `adapter/apidto`, `net/http`, `nhooyr.io/websocket` | Phase 3 |
| `adapter/arbcli` | Command table, generic runner, composite commands, output, exit codes, server selection. | `apidto`, `apiparity`, `restclient`, `buildinfo`, Cobra, a YAML parser | Phase 3 |
| `cmd/arb` | Composition root only. | `adapter/arbcli`, `adapter/buildinfo`, existing `github.com/mattn/go-isatty` for terminal detection | Phase 3 |

One import-boundary test enforces this table. Phase 1 adds the test with the rows for `apidto` and `buildinfo`, and later phases add rows as their packages arrive. Tests that need the real server stack live in the `cmd/arbitron` test package, next to `initStartedDomain`, `domainStack.httpDeps()` and `domainStack.mcpDeps()`.

### Spec coverage and completion gates

| Spec outcome/contract | Owning phases and evidence |
|---|---|
| All retained capabilities, including both layout retries; equivalent answers and access restrictions | Phases 1–2 define canonical operations and fixtures; phase 3 maps every retained row except the three owner-approved token-management CLI exclusions; phase 4 completes interactive send; phase 5 requires full MCP↔REST equality with no retained-tool exemptions |
| Clean-shell authoring, library content, runs, interactive participation, traces/variables, lifecycle and administration | Phase 4 real-binary local-mode acceptance test consumes phases 1–3; fixtures cover valid lifecycle states and both layout retries |
| Discovery, positional identifiers, safe file/stdin/environment inputs, typed overrides, RFC 3339, explicit list windows | Phase 2 pagination; phase 3 command/discovery table and input tests; phase 5 updates MCP input mappings |
| JSON/table/quiet output, machine-readable errors, exit codes 0–8, versions and server selection | Phase 3 scripting/TLS/compatibility tests; phase 4 timeout, reconnection, terminal-run and interrupt tests |
| Samples, loaded workflows/library repairs, operational scripts, installation and agent instructions | Phase 4 distribution/script/doc checks; phase 5 behavior-preserving repairs and before/after evidence for each operator server |
| Dashboard preservation and scope limits | Existing REST behavior is characterized in phase 1 and preserved; each phase runs the dashboard gate. Only local mode is supported/tested; environment-token presentation is a convenience. No login/credential storage, Windows/TUI, automatic startup, cache, telemetry or update checks are introduced |
| Owner decisions and absent producers | Data Provenance sections name producer tasks and recorded owner decisions. Token policy and the recorded pre-split repairs are resolved in the shared plan README; any newly found unclear permissions, behavior-changing repair or dashboard product choice blocks its affected gate until resolved |

## 1. Purpose and scope

Create the single definition of every response shape and every redaction, and make REST use it **without changing any JSON that REST returns today**. This is the foundation that phase 2's new routes and phase 5's MCP convergence both build on.

In scope:

- `adapter/apidto`: types for every REST response that is (or will be) paired with an MCP tool.
- `adapter/apimap`: mapping functions, redaction rules and the shared error classifier.
- REST handlers switch to `apimap` and `apidto`, including handlers that currently write domain structs straight to the response.
- `adapter/buildinfo`: the shared home of version metadata. `arbitron version` and the MCP server version read from it.
- The import-boundary test.

Out of scope for this phase:

- Any change to MCP output. MCP still returns its current shapes until phase 5.
- Any new route. That is phase 2.
- `/health` changes. That is phase 2.
- Response types for routes that serve only the browser: device and auth flows, webhooks, dashboard stats, graph state and layout views. These stay in `adapter/http` **(my call)**, because they are not part of parity.

### Spec ↔ idea-doc reconciliation

The idea doc's build order put the MCP switch to shared types in part A. The spec requires a read-only check of loaded workflows **before** rollout, which can only run against a server that already has `@lib` REST routes and the version handshake (phases 2 and 4). So the MCP switch moves to phase 5, and this phase is non-breaking. The spec is the source of truth. The idea doc is unchanged.

## 2. Existing architecture this phase extends

- REST handlers in `adapter/http` define their response types and mapping functions next to each handler. Examples are `instanceResponse` and `toInstanceResponse`, `summaryDTO`, `enrichedSummaryDTO` and `toEnrichedSummaryDTO` (which applies the submitter-identity rule through its `revealIdentity` argument), `nodeExecutionResponse`, `variableSnapshotResponse` and `interventionResponse`, all in `adapter/http/instance_handler.go`. Further types live in `notification_handler.go` and `token_handler.go`.
- Some handlers write domain values directly. Examples are `adapter/http/workflow_handler.go:190` and `:619` (a workflow value) and `adapter/http/schedule_handler.go` (`Schedule.WireMap()`). The plan takes a complete inventory.
- `instanceResponse.Layout` embeds the domain type `layout.View`.
- Error mapping is spread across handlers. Examples are `mapEngineError` and `mapEngineErrorCode` in `instance_handler.go`, and per-handler `WriteError` calls in `adapter/http/errors.go`. The codes in use include `BAD_REQUEST`, `NOT_FOUND`, `INTERNAL_ERROR`, `CONFLICT`, `FORBIDDEN`, `UNAUTHORIZED`, `UNAUTHENTICATED`, `UNAVAILABLE` and a handful of specific codes.
- Version metadata lives in package-main variables in `cmd/arbitron/version.go`, stamped by `-X main.version` and its siblings in `Makefile` (`DIST_LDFLAGS`) and `.github/workflows/build.yml`.
- The MCP server is constructed with a hard-coded version string: `adaptmcp.NewServerWithDeps("arbitron", "0.1.0", ...)` at `cmd/arbitron/main.go:1667` and `:1788`.

The hexagonal layering stays as it is: domain defines ports, adapters satisfy them, and `cmd/arbitron` wires them. `apidto` and `apimap` are adapter-layer packages. Neither is imported by `domain/`.

## 3. Components

### 3.1 `adapter/apidto` — response types

- One type for each existing JSON REST response paired with an MCP tool. Phase 2 adds types for new JSON routes; do not claim an existing raw-file or 204 response already has a JSON producer.
- Field names and JSON tags reproduce **exactly** the JSON REST emits today, including `omitempty` choices and empty-list versus null behaviour.
- Where a response embeds a domain type, `apidto` defines its own equivalent type (for example the layout view), so the package imports nothing under `domain/` or `adapter/`.
- Consumers: `adapter/http` now, `adapter/apimap` now, `adapter/restclient` and `adapter/arbcli` from phase 3, and `adapter/mcp` from phase 5.
- Its internals can change freely as long as the JSON it produces does not. The golden tests (§8) pin that.

### 3.2 `adapter/apimap` — mappers, redactions, error classifier

- **Mappers:** domain value to `apidto` type. They replace the handler-local `to*Response` functions.
- **Redactions live here, so no surface can skip them:**
  - the submitter-identity rule (reveal only to the owner or an admin);
  - never returning a webhook secret hash;
  - redacted Teams notification webhook URLs (`domain/config/teams.go:RedactWebhookURL`). Instance inbound-webhook URLs are a separate existing field (`adapter/http/instance_handler.go:toInstanceResponse`); preserve its current authorized projection rather than silently applying the Teams redactor.
- **Error classifier:** a domain error (sentinels from `domain/instance`, `domain/identity`, `domain/provider`, `domain/workflow`, `domain/engine` and others) maps to an HTTP status and a REST error code string. Unknown errors map to 500 `INTERNAL_ERROR`. The existing `WriteError` sink logs status and stable code only for 5xx failures, excluding arbitrary service/provider detail; phase 1 task 5 supplies a response-and-log regression test without changing public response bytes. Existing REST mapper functions delegate to it rather than duplicating its rules. Where a handler today maps an error to a status or code that differs from the classifier, the handler's current behaviour wins: either the classifier adopts it, or the handler keeps a documented local override. REST's wire behaviour does not change in this phase.
- Consumers: `adapter/http` now; `adapter/mcp` in phase 5.

### 3.3 REST handlers adopt the shared types

- Every JSON handler on a parity-relevant route builds its response through `apimap` and writes an `apidto` value. Preserve raw/204 legacy handlers until phase 2 adds canonical JSON counterparts.
- Handlers that wrote domain values directly get an `apidto` type that reproduces the current JSON.
- No route, status code, error code or response JSON changes. Existing raw-file responses and 204 responses also remain unchanged. Their canonical JSON counterparts are additive work in phase 2.

### 3.4 `adapter/buildinfo`

- It holds version, commit and build date, with the same development fallback values as today (`dev`, `none`, `unknown`).
- `Makefile` (`DIST_LDFLAGS`) and `.github/workflows/build.yml` move their `-X` targets from `main.*` to this package.
- `cmd/arbitron`'s `version` subcommand and root `--version` template read from it, and still print the same text (`arbitron <version> (commit ..., built ...)`).
- The composition root passes the build-info version to `adaptmcp.NewServerWithDeps` in place of the literal `"0.1.0"` (`main.go:1667`, `:1788`). This is the version reported in the MCP initialize handshake. The tool output is unchanged.

### 3.5 Import-boundary test

A Go test that lists each guarded package's transitive imports and fails when a forbidden prefix appears. Phase 1 rows:

- `adapter/apidto` must not import anything under `domain/` or `adapter/`.
- `adapter/buildinfo` must not import anything under `domain/` or `adapter/`.

Later phases add their own rows (`apiparity`, `restclient`, `arbcli`, `cmd/arb`).

## 4. Data flow

```
HTTP request → handler (adapter/http) → existing domain service (unchanged)
            → apimap.<mapper>(domain value, caller context for redaction)
            → apidto value → WriteJSON (unchanged)
error path:  handler → apimap error classifier → (status, code) → WriteError (unchanged envelope)
version:     ldflags → adapter/buildinfo → cmd/arbitron version command
                                         → NewServerWithDeps(version) (MCP initialize)
```

## 5. Data Provenance

| Leaf input | Existing producer (`file:symbol`) or explicit dependency |
|---|---|
| Instance state, workflow snapshot, timestamps, webhook fields | `domain/engine/engine.go:Engine.GetInstance` → `adapter/http/instance_handler.go:toInstanceResponse`; `isInteractiveNode` derives interactive fields from the snapshot |
| List enrichment (labels, submitter, child counts, queue positions) | `domain/engine/engine.go:Engine.ListEnriched` → `domain/engine/enricher.go:InstanceEnricher.Enrich` → `adapter/http/instance_handler.go:toEnrichedSummaryDTO` |
| Caller identity, dismissed IDs and dismissal projection | `adapter/http/auth_middleware.go:AuthMiddleware.Handler` → `domain/identity/identity.go:FromContext`; `adapter/http/current_user.go:DefaultUserResolver.CurrentUser`; `domain/instance/dismissal.go:DismissalRepository.DismissedIDs`; `adapter/http/instance_handler.go:InstanceHandler.List` |
| Trace, node trace, variables, variable history, interventions | `domain/engine/engine.go:Engine.GetTrace`, `GetNodeTrace`, `GetVariables`, `GetVariableHistory`, `GetInterventions`; response projections `adapter/http/instance_handler.go:toNodeExecutionResponse`, `toVariableSnapshotResponse`, `toInterventionResponse` |
| Layout view and retry result | `adapter/http/instance_handler.go:InstanceHandler.instanceLayout`; `adapter/http/layout_handler.go:LayoutQueryService`, `LayoutHandler.RetryWorkflowLayout`, `RetryInstanceLayout` |
| Workflow definitions, lists, statistics, files, validation | `domain/workflow/service.go:Service.Load`, `List`, `Stats`, `ListFiles`, `WriteFile`, `DeleteFile`; `adapter/http/workflow_handler.go:WorkflowHandler.Validate`, `ReadFile`; `adapter/filesystem/file_reader.go:FileReaderAdapter.ReadFile` |
| Schedules and run-now results | `domain/schedule/service.go:Service.Create`, `List`, `Get`, `Update`, `Delete`, `RunNow`; `domain/schedule/schedule.go:Schedule.WireMap` defines the projection preserved by `adapter/http/schedule_handler.go:ScheduleHandler` |
| Notifications | `domain/notification/ports.go:Repository`; scoped by `adapter/http/notification_handler.go:notifOwnerID`, projected by `NotificationHandler.List`, `UnreadCount`, `MarkRead`, `Dismiss` |
| Token metadata and one-time creation result | `domain/identity/token_service.go:TokenService.Mint`, `List`, `Revoke`; `adapter/http/token_handler.go:toTokenView`, `createTokenResponse`. **RESOLVED OWNER DECISION DEP-TOKEN-POLICY (2026-12-04, option A):** `token_*` stay retained MCP tools with their REST routes and stay in MCP↔REST equality (`token_create` keeps its one-time plaintext). The `arb` CLI permanently has no token command and never prints a token (spec non-goal; tokens are meaningless in local mode). Parity rows carry `CLIExclusion: "spec non-goal: token management"` (phase 2 task 13); phase 3 task 11 pins exactly those three exclusions |
| User/role results | `adapter/http/user_handler.go:UserHandler.List`, `SetRole`, `toUserView` |
| System settings, queue config, Teams redaction | `domain/settings/service.go:Service.Get`, `Update`; `domain/config/settings.go:SettingsStore.GetTeams`, `SetTeams`; `domain/config/teams.go:RedactWebhookURL`; `adapter/http/server.go:SystemHandler` |
| Secret-bearing successful projections | `domain/settings/service.go:publicValues` copies `CatalogURL` verbatim; `adapter/mcp/tools_connection.go:metaOf` copies base URL/extras. **RESOLVED OWNER DECISION DEP-SECRET-OUTPUT (2026-12-04, option A):** phase 2 task 3 supplies `apimap.RedactURLCredentials` for connection projections and applies it in `apimap.SystemSettings`, so settings `catalogUrl` is redacted on REST, MCP and the dashboard (credential-free URLs unchanged), with a domain guard rejecting redacted values on update. Do not claim the Teams redactor covers these fields |
| Error statuses/codes and nil/empty behavior | `adapter/http/errors.go:ErrorResponse`, `WriteError`; `adapter/http/instance_handler.go:mapEngineError`, `mapEngineErrorCode`; per-handler error functions and response literals named above are the characterization baseline |
| Version, commit, build date | `cmd/arbitron/version.go:version`, `commit`, `date`; `Makefile:VERSION`, `COMMIT`, `DATE`, `DIST_LDFLAGS`; `.github/workflows/build.yml` build step |
| Shared DTOs, mappers, classifier and stamped build-info | **PLANNED PRODUCER DEP-SHARED:** phase 1 tasks 1 and 3–5 create `adapter/buildinfo`, `adapter/apidto`, `adapter/apimap` from these verified inputs; task 2 characterizes the real router, and task 6 guards imports. Execute and verify these tasks before downstream consumers; planned code is not shipped code |
| Characterization fixtures and import inventory | Existing handlers above plus `cmd/arbitron/started_domain_test.go:initStartedDomain`; new golden capture and import-boundary checker are phase-1 tasks under DEP-SHARED |

Dependency labels are shared across the phase set. A planning dependency is closed by a named producer task with inputs, wiring and tests; downstream execution still requires that producer to be implemented and verified. See the shared plan README dependency ledger. An unsupplied owner/operator decision remains unresolved. Permission ambiguity, behavior-changing repairs and dashboard product choices must be escalated to the owner, never resolved by expanding access or changing workflow intent.

### Deferred to plans

- A complete inventory of `adapter/http` handlers on parity-relevant routes that write domain values directly, and an `apidto` type for each.
- `apidto` type names and fields, which must reproduce the current JSON exactly.
- The golden-capture harness. It records current REST JSON for representative fixtures of every parity-relevant route **before** any type moves. Normalize transport metadata only: successful variables bodies and raw file content bypass normalization, and authored manifest/config/output/conversation subtrees and prose fields retain caller values, including UUID/date/revision-looking content; server-issued presentation revisions/timestamps normalize while retained positions remain exact.
- Editing the `-X` targets in `Makefile` and `.github/workflows/build.yml`, plus any installer or release test that greps for `main.version`.
- Wiring the build-info version into both `NewServerWithDeps` call sites in `cmd/arbitron/main.go`.
- Whether any handler-specific error code (for example `LAST_ADMIN` or `INVALID_SETTINGS`) is better kept as a documented local override than folded into the classifier.

## 6. Integration seams

- **Reused:** every domain service and repository port the handlers already use. No domain change.
- **Extended:** `adapter/http` handlers now depend on `apimap` and `apidto` instead of local types.
- **New seam:** `adapter/buildinfo`, read by the composition root.
- **Dashboard:** unaffected by construction, because REST JSON is unchanged. The dashboard gate (`npx tsc --noEmit`, `npx vitest run`) is run to confirm.

## 7. Error handling

- REST status codes and error codes are unchanged. The classifier is introduced behind the existing behaviour and pinned by golden tests for failure responses as well as successes.
- Unknown errors keep mapping to 500 `INTERNAL_ERROR` with a generic message. Internal details stay in server logs, as today.
- A mapper given a missing optional value (a nil pointer or an empty map) omits or emits the field exactly as the handler did before.

## 8. Testing — STRICT TDD (all five categories required)

Characterization goldens are written and passing **before** any type is moved. For each refactor, add a failing mapper or boundary test first, observe the intended failure, implement the smallest change, then refactor with all characterization tests green. Use synthetic secrets in fixtures.

- **Happy path:** each `apimap` mapper, given a representative domain fixture, produces JSON identical to the golden captured from the current handler.
- **Success:** every parity-relevant REST route returns semantically identical JSON before and after the refactor, for success fixtures. `arbitron version` prints the stamped version from build-info. The dashboard gate passes.
- **Failure:** a non-owner, non-admin never receives the submitter identity. No response ever contains a webhook secret hash. Teams webhook URLs stay redacted; inbound instance webhook URLs retain the existing authorized shape. The import-boundary test fails when `apidto` or `buildinfo` gains a forbidden import (the checker is itself tested with a deliberately bad import set).
- **Error:** an unknown error maps to 500 `INTERNAL_ERROR`. Every domain sentinel the old mappers handled maps to the same status and code through the classifier. Failure-response goldens are unchanged.
- **Edge case:** an unstamped build reports the development fallback values. Empty lists keep their current `[]` or `null` behaviour. Nil optional pointers are omitted as today. An instance with an empty or unavailable layout serializes as today.
