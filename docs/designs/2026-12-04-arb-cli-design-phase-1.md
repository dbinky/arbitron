# `arb` CLI — Design Phase 1: Shared response shapes (no wire change)

**Spec:** `docs/specs/2026-12-04-arb-cli-spec.md`
**Idea doc (context only):** `docs/ideas/arbitron-cli.md`
**Phase set:** 1 Shared response shapes · 2 REST parity, version handshake, parity table · 3 `arb` core · 4 Watch, interactive, reference check, distribution, docs · 5 MCP convergence and rollout.

## 0. Decisions that span all five phases

These were settled during the design brainstorm and apply to every phase doc.

| Decision | Outcome |
|---|---|
| Phase order | Five phases, built **in order on one branch, ending in one PR**. Phases 1–4 are purely additive for existing clients: each leaves the branch green and deployable on its own. Every breaking MCP change lives in phase 5, and every phase-5 commit comes after every phase 1–4 commit, so the branch can be merged in two steps (see phase 5, "Split point and gate"). |
| Shared shapes | Response types are split from mapping code. A types-only package (`adapter/apidto`) is imported by the server and by `arb`. A mapping package (`adapter/apimap`) is server-only. |
| CLI output | `arb` writes the REST body to stdout unchanged: re-indented (not decoded and re-encoded) when stdout is a terminal, and passed through as-is when redirected. It decodes typed fields only where it needs them. |
| Errors | "Same answers" covers successful results. Failures carry the same stable REST error code on both surfaces; message text may differ. One shared classifier maps domain errors to an HTTP status and a code. |
| Version | Build metadata moves out of `cmd/arbitron` variables into a small shared build-info package that both binaries read. ldflags still set it. |
| Interactive send | REST accepts the message and returns 202, then runs the turn on a server-lifetime context. The CLI waits for the reply by default. MCP stays synchronous and (in phase 5) returns the reply. |
| Command definitions | One declarative command table, run by a generic runner, is the single source for the Cobra tree, help, `arb commands --json` and the parity test's `arb` column. |
| Parity table | One dependency-free parity table (phase 2). The command table points into it by tool name. A REST method and path are recorded only once. |
| Obsolete-field list | A committed key-difference file, kept honest by phase 2's parity harness, frozen in phase 5. |

### Package map (shared across phases)

| Unit | Single job | May import | Introduced |
|---|---|---|---|
| `adapter/apidto` | Response types only. Holds its own copies of any domain type a response embeds (for example a copy of `layout.View`). Later also the health response type and the API version constant. | Standard library only. **Nothing under `domain/` or `adapter/`.** | Phase 1 |
| `adapter/apimap` | Mapping from domain values to `apidto` types. Holds the redaction rules and the error classifier. | `domain/...`, `adapter/apidto` | Phase 1 |
| `adapter/buildinfo` | Version, commit and build date, stamped by ldflags. | Standard library only | Phase 1 |
| `adapter/apiparity` | Parity table and the embedded key-difference file. | Standard library only. Nothing under `domain/` or `adapter/`. | Phase 2 |
| `adapter/restclient` | HTTP and websocket client for the REST API. | `adapter/apidto`, `net/http`, `nhooyr.io/websocket` | Phase 3 |
| `adapter/arbcli` | Command table, generic runner, composite commands, output, exit codes, server selection. | `apidto`, `apiparity`, `restclient`, `buildinfo`, Cobra, a YAML parser | Phase 3 |
| `cmd/arb` | Composition root only. | `adapter/arbcli`, `adapter/buildinfo` | Phase 3 |

One import-boundary test enforces this table. Phase 1 adds the test with the rows for `apidto` and `buildinfo`, and later phases add rows as their packages arrive. Tests that need the real server stack live in the `cmd/arbitron` test package, next to `initStartedDomain`, `domainStack.httpDeps()` and `domainStack.mcpDeps()`.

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

- One type for every REST response that is or will be paired with an MCP tool.
- Field names and JSON tags reproduce **exactly** the JSON REST emits today, including `omitempty` choices and empty-list versus null behaviour.
- Where a response embeds a domain type, `apidto` defines its own equivalent type (for example the layout view), so the package imports nothing under `domain/` or `adapter/`.
- Consumers: `adapter/http` now, `adapter/apimap` now, `adapter/restclient` and `adapter/arbcli` from phase 3, and `adapter/mcp` from phase 5.
- Its internals can change freely as long as the JSON it produces does not. The golden tests (§8) pin that.

### 3.2 `adapter/apimap` — mappers, redactions, error classifier

- **Mappers:** domain value to `apidto` type. They replace the handler-local `to*Response` functions.
- **Redactions live here, so no surface can skip them:**
  - the submitter-identity rule (reveal only to the owner or an admin);
  - never returning a webhook secret hash;
  - redacted webhook URLs.
- **Error classifier:** a domain error (sentinels from `domain/instance`, `domain/identity`, `domain/provider`, `domain/workflow`, `domain/engine` and others) maps to an HTTP status and a REST error code string. Unknown errors map to 500 `INTERNAL_ERROR`. Existing REST mapper functions delegate to it rather than duplicating its rules. Where a handler today maps an error to a status or code that differs from the classifier, the handler's current behaviour wins: either the classifier adopts it, or the handler keeps a documented local override. REST's wire behaviour does not change in this phase.
- Consumers: `adapter/http` now; `adapter/mcp` in phase 5.

### 3.3 REST handlers adopt the shared types

- Every handler on a parity-relevant route builds its response through `apimap` and writes an `apidto` value.
- Handlers that wrote domain values directly get an `apidto` type that reproduces the current JSON.
- No route, status code, error code or JSON byte changes.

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

| Input | Producer that feeds it in production |
|---|---|
| Instance, summary, enriched summary values | `adapter/http/instance_handler.go` `InstanceService` methods (the engine), unchanged |
| Node execution, variable snapshot, intervention values | Same `InstanceService` methods behind `GetTrace`, `GetVariables`, `GetVariableHistory` and `GetInterventions`, unchanged |
| Layout view embedded in instance responses | `InstanceHandler.instanceLayout` (`instance_handler.go:533`) via `LayoutQueryService`, unchanged |
| Caller identity for the submitter-identity rule | `domain/identity.FromContext` on the request context (set by `adapter/http/auth_middleware.go`), as today |
| Workflow values written by `WorkflowHandler` | The workflow service calls already in `workflow_handler.go`, unchanged |
| Schedule values | `Schedule.WireMap()` callers in `schedule_handler.go`, unchanged |
| Notification and token values | Existing services in `notification_handler.go` and `token_handler.go`, unchanged |
| Domain error sentinels for the classifier | The existing sentinels the current REST mappers already match |
| Version, commit, date | `Makefile` `VERSION`/`COMMIT`/`DATE` via `DIST_LDFLAGS`; `.github/workflows/build.yml` ldflags. Development fallbacks when unstamped |

No input in this phase lacks a producer. There are no unresolved dependencies.

### Deferred to plans

- A complete inventory of `adapter/http` handlers on parity-relevant routes that write domain values directly, and an `apidto` type for each.
- `apidto` type names and fields, which must reproduce the current JSON exactly.
- The golden-capture harness. It records current REST JSON for representative fixtures of every parity-relevant route **before** any type moves.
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

Characterization goldens are written and passing **before** any type is moved. Every subsequent change must keep them green.

- **Happy path:** each `apimap` mapper, given a representative domain fixture, produces JSON identical to the golden captured from the current handler.
- **Success:** every parity-relevant REST route returns semantically identical JSON before and after the refactor, for success fixtures. `arbitron version` prints the stamped version from build-info. The dashboard gate passes.
- **Failure:** a non-owner, non-admin never receives the submitter identity. No response ever contains a webhook secret hash. Webhook URLs stay redacted. The import-boundary test fails when `apidto` or `buildinfo` gains a forbidden import (the checker is itself tested with a deliberately bad import set).
- **Error:** an unknown error maps to 500 `INTERNAL_ERROR`. Every domain sentinel the old mappers handled maps to the same status and code through the classifier. Failure-response goldens are unchanged.
- **Edge case:** an unstamped build reports the development fallback values. Empty lists keep their current `[]` or `null` behaviour. Nil optional pointers are omitted as today. An instance with an empty or unavailable layout serializes as today.
