# `arb` CLI — Design Phase 5: MCP convergence and rollout

**Spec:** `docs/specs/2026-12-04-arb-cli-spec.md`
**Idea doc (context only):** `docs/ideas/arbitron-cli.md`
**Depends on:** Phases 1–4, all deployed before this phase merges (see §2).
**Cross-phase decisions and package map:** see phase 1, §0.

## 1. Purpose and scope

Make MCP return the same answers as REST, remove the nonfunctional subscribe tools, and complete the rollout repairs. This is the **only breaking phase**: MCP response shapes, MCP error text, settings keys and the tool list change. The additive REST/CLI prerequisites must already satisfy the canonical contracts before convergence.

In scope:

- Every MCP tool returns its parity row's `apidto` type, built by `apimap`.
- MCP settings keys become camelCase (for example `catalogUrl`, `teamsWebhookUrl`).
- MCP tool errors carry the shared REST error code.
- `interactive_send_message` stays synchronous and returns the same captured completed-turn result as waiting REST/CLI send.
- Delete the four subscribe tools and `adapter/mcp/subscriptions.go`.
- The per-row shape test: MCP JSON equals REST JSON.
- Repairs: bundled samples, docs, agent operating instructions, loaded workflows and private/shared library content on operator servers.
- `docs/reference/mcp-response-changes.md`, the release-notes source.
- The rollout gate: the split point, the "before" check, and the "after" check.

Out of scope: any change to REST, `arb` behaviour, or the release pipeline.

## 2. Split point and gate (required ordering)

The branch is built in order and delivered through **two sequential PRs and deployments**, with a recorded phase-4 split point.

1. **Split point.** The last phase-4 commit. **Every phase-5 commit comes after every phase 1–4 commit on the branch.** The plan stage must order tasks so that no phase-5 change (MCP shapes, subscribe removal, MCP error codes, phase-5 docs) lands before the split point, and must mark the split-point commit so the first-step PR can be cut from it.
2. **Step one.** A PR of the branch up to the split point is merged and deployed. Phases 1–4 are additive, so existing MCP clients and loaded workflows keep working.
3. **"Before" check.** DEP-ROLLOUT requires an operator-supplied server inventory, confirmed scan identity/scope, and actual findings. For each operator server, the operator runs `arb workflow check-refs`, supplying that server with `--server` or `ARB_SERVER`. **The operator server list is never committed.** No hostname, port or address appears in the repo or in the PR. The phase-5 PR records each server's findings under a neutral label ("server A", "server B", ...), never by address.
4. **Pre-deploy repairs (my call).** Where a repair also works on the phase-4 build, apply it through the normal workflow update path **before** phase 5 deploys, so there is no breakage window. An example is moving an agent prompt from the subscribe tools to `arb instance watch`. Each repair must preserve the workflow's intended behaviour.
5. **Step two.** The rest of the branch (phase 5) merges, with the "before" findings in its PR, and deploys.
6. **Remaining repairs,** including private/shared library content, through the normal workflow/content update path. A repair that cannot be made without changing a workflow's behaviour is **raised with the owner**, not made.
7. **"After" check.** `arb workflow check-refs` must come back **clean with complete authorized local-mode scope** on every operator server. Triage uncertain semantic/field candidates and record their disposition; unreadable or unscanned content cannot be called clean. The result is recorded in the PR under the same neutral labels.

## 3. Existing architecture this phase changes

- MCP tools (`adapter/mcp/tools_*.go`) marshal their own results through `MarshalResult` (`adapter/mcp/helpers.go:24`). Several return raw domain structs with PascalCase keys and no derived fields. Examples are `instance_get`, the trace and variables tools, and the enriched summaries in `instance_list`.
- MCP system settings tools use snake_case keys (`catalog_url`, `teams_webhook_url`, `adapter/mcp/tools_system.go`).
- MCP tool errors are free-text `NewToolResultError` strings with no code.
- `interactive_send_message` (`adapter/mcp/tools_interactive.go:69`) calls the synchronous `HandleMessage` and returns `{"status":"sent","instanceId":...}`.
- The subscribe tools register with `SubscriptionManager` (`adapter/mcp/subscriptions.go`), whose event callback is never set in production. It has no other users.
- MCP is served both over HTTP (`/mcp`) and over stdio. Both are built with `NewServerWithDeps` (`cmd/arbitron/main.go:1667`, `:1788`), so the changes apply to both.
- Phase 2 left the parity harness, four temporary subscribe rows, and the key-difference guard. Phase 4 left `check-refs`.

## 4. Components

### 4.1 MCP tools return shared types

Every retained tool builds its result with the same `apimap` mapper as its parity row's REST handler, and returns the resulting `apidto` value. Redactions are therefore identical by construction. Tool handlers that still read repositories directly, or apply authorization themselves, are re-pointed at the service logic phase 2 moved (the existing audit gate, extracted interactive history/result reads, shared `@lib` routing rules and shared administrative services delivered under DEP-PARITY). Input conversions and any newly added pagination parameters must match the logical command mappings; update schema fixtures and discovery without changing safe CLI flags. Tool descriptions change only where a shape or behaviour changed.

### 4.2 MCP error codes

A tool failure is reported as an MCP tool error whose text is a JSON object: `error` with `code` and `message`. The code comes from the shared classification for the equivalent canonical REST operation, including any documented compatibility override. MCP must not expose raw service/provider errors: preserve REST sanitization/redaction for internal failures. The message may differ. REST keeps its existing flat `{"error":"message","code":"CODE"}` envelope; the nested MCP tool-error text is a transport wrapper, not a REST wire change.

### 4.3 `interactive_send_message` returns the reply

It remains synchronous through the shared internal turn operation from phase 2 and returns the exact result captured for that turn before releasing its guard. Existing `HandleMessage` callers can retain their error-only signature. The MCP result equals the completed-result JSON read by waiting `arb`, including session-completion output. It does not equal the asynchronous POST's 202 acceptance receipt, and must not be reconstructed from the latest current-node history after the turn. DEP-INTERACTIVE must be implemented and verified first. Errors follow §4.2; an overlapping turn reports `CONFLICT`.

### 4.4 Remove the subscribe tools

Delete `instance_subscribe`, `instance_unsubscribe`, `system_subscribe`, `system_unsubscribe`, `adapter/mcp/subscriptions.go`, and its construction and wiring. Delete their four temporary active parity rows, but preserve all four names in the frozen embedded historical rule list used by `check-refs`. Afterwards, the parity test fails if any MCP tool lacks a REST route.

### 4.5 Shape test (replaces the key-difference guard)

The phase-2 per-row harness now asserts, for every non-exempt row:

- **Success fixtures:** MCP JSON equals the canonical REST result JSON (compared as parsed JSON, not byte for byte). For interactive send compare completed turn results; test acceptance separately. Use independently seeded equivalent stacks for mutations. Include both automatic layout retries, group-resolution abandonment, visibility changes, explicit pagination and all redaction/derived fields.
- **Failure fixtures** (not found, forbidden, invalid, conflict): MCP's error code equals REST's.

The key-difference guard is retired. The **compatibility-rule file (the key-difference file) and historical removed-tool list are frozen**, not deleted: they remain the embedded rule sources for `check-refs` and the source for the release-notes document.

Any default, permission, dismissal-filtering or derived-field mismatch must be discovered in the phase-2 fixtures and resolved before the split point when REST changes are necessary. Unclear permissions/defaults are escalated to the owner; no silent choice or normalization is allowed. Phase 5 cannot retain a known mismatch and still claim parity. In particular, the current REST instance list applies dismissal filtering beyond `Engine.ListEnriched`; shared mapping alone does not make the MCP list equivalent.

### 4.6 Release-notes document

`docs/reference/mcp-response-changes.md`, committed. It is generated from:

- the frozen key-difference file (per tool: old keys → new shape);
- the persistent removal list for the four subscribe tools (use `arb instance watch` / `arb system watch` instead);
- the new MCP error shape (§4.2);
- the `interactive_send_message` reply change (§4.3);
- the settings key rename to camelCase.

A test checks that the document covers every tool in the key-difference file, so it can't silently drift. **The release pipeline is not changed.** `release.yml` sets no release body, and the operator links or pastes this document into the release body when tagging.

### 4.7 Repairs

- **Bundled samples (`samples/**`):** search for the removed tool names and the frozen old keys, fix any hits (an agent template that tells an agent to call an MCP tool is rewritten to use `arb`), and run every sample's tests.
- **Agent operating instructions:** `plugin/skills/workflow-running.md` (currently lists the subscribe tools), the MCP section of AGENTS.md and its `@lib` access notes, and any skill, goal statement or orchestrator instruction in this repo that tells an agent to use the Arbitron MCP tools. They get the `arb` equivalent. MCP stays documented as supported.
- **README:** the changed MCP shapes, the removed subscribe tools, and a link to the release-notes document.
- **Specs and designs** that describe the subscribe tools as working get a short "superseded" note pointing at the release-notes document. Historical text is not rewritten **(my call)**.
- **Loaded workflows and private/shared library content on operator servers:** driven by the "before" findings (§2), through the normal workflow/content update paths only, never by editing server storage by hand. Account for library shadowing and shared-file live-read effects. Repairs preserve behavior; a changed workflow outcome, unclear permission rule or dashboard product choice is raised with the owner and remains an unresolved gate.

### 4.8 Public-repo rule

Nothing committed in this phase, including the PR text, names an operator server, hostname, port, address, or person. Findings are recorded under neutral server labels.

## 5. Data flow

```
MCP tool call → handler → same service method as REST → apimap → apidto → MarshalResult
             error → classifier → tool error {"error":{"code","message"}}
interactive_send_message → shared turn operation (sync) → captured canonical turn result
Rollout:
  split point → deploy phases 1–4 → check-refs per server (operator-supplied --server)
  → findings in PR (neutral labels) → pre-deploy repairs → deploy phase 5
  → remaining repairs → check-refs per server must be clean
```

## 6. Data Provenance

| Leaf input | Existing producer (`file:symbol`) or explicit dependency |
|---|---|
| MCP registrations, success bodies and error wrappers | `adapter/mcp/register.go:RegisterAllTools`; `adapter/mcp/helpers.go:MarshalResult`; production `Register*Tools`/handlers in `adapter/mcp/tools_*.go`. Domain result sources are phase 1 §5 and phase 2 §5 |
| Canonical result DTOs, shared mappers and error codes | **Planned producers DEP-SHARED / DEP-PARITY:** phase 1 tasks 3–5 produce DTOs, mappers and classification; phase 2 tasks 3–9 produce the service/route bindings and tasks 13–15 produce the complete operation table and fixtures; existing REST source of truth is `adapter/http/server.go:NewRouterFromDeps`, `adapter/http/errors.go:ErrorResponse`, `WriteError` and the handler projections inventoried earlier |
| Derived list/dismissal/redaction context | `domain/engine/engine.go:Engine.ListEnriched`; `adapter/http/instance_handler.go:InstanceHandler.List`, `toEnrichedSummaryDTO`; `adapter/http/current_user.go:DefaultUserResolver.CurrentUser`; `domain/instance/dismissal.go:DismissalRepository`; `domain/config/teams.go:RedactWebhookURL`. Matching this requires equivalent queries/filters as well as a common mapper |
| Synchronous reply/completion content | `domain/engine/conversation.go:conversationHandler.HandleMessage`, `handleNormalResponse`, `handleSessionCompletion`, `persistTurn` produce the underlying content but return no captured result. **Planned producer DEP-INTERACTIVE:** phase 2 tasks 10–12 expose the durable correlated result and service through both production roots; latest current-node history is not a valid substitute |
| Removed-tool identities and wiring | `adapter/mcp/tools_streaming.go:RegisterStreamingTools`; `adapter/mcp/subscriptions.go:SubscriptionManager`; `adapter/mcp/server.go:NewServerWithDeps`; `cmd/arbitron/main.go:runServe`, `runMCP` |
| Before/after shape fixtures | `cmd/arbitron/started_domain_test.go:initStartedDomain`; `cmd/arbitron/main.go:domainStack.httpDeps`, `mcpDeps`; **Planned producer DEP-PARITY:** phase 2 tasks 13–15 deliver per-row fixtures and isolated mutation stacks. Human decisions about observed permission/default contradictions remain separate gates below |
| Release-note field/semantic changes and retained checker rules | Old handler results and canonical REST results above are the evidence. **Planned producer DEP-CHECK-RULES:** phase 2 task 13 defines embedded compatibility/removal data and task 15 captures legacy shape/semantic evidence; deleting active parity rows must not delete this input |
| Release-notes artifact and release publication | `.github/workflows/release.yml` upload step currently has no body. `docs/reference/mcp-response-changes.md` and its coverage check are new phase-5 outputs derived from DEP-CHECK-RULES; the operator must attach/link that artifact when tagging |
| Operator server inventory, per-server scan identities, before/after findings, and repair approval where behavior would change | **UNRESOLVED DEPENDENCY DEP-ROLLOUT:** external operator inputs/evidence have not been supplied. Keep server addresses private, receive them at runtime, and record only neutral labels and findings. A chosen runtime-input policy is not evidence that every operator server has been checked |
| Reference-check output and complete local-mode scan | **Planned producers DEP-CLI / DEP-PAGING:** phase 2 tasks 2, 7–8 produce list windows and exact-scope reads; phase 4 task 5 produces the scanner and complete-scan report. **Open human gate DEP-SCAN-SCOPE:** other users’ private content is not made readable by these producers. Existing `domain/workflow/service.go:Service.List` and `domain/workflow/library_service.go:Service.LibraryList` expose caller-private and visible shared content only |
| Repair source files and behavioral fixtures | Committed `samples/**`, `samples/_lib/**`, `plugin/skills/workflow-running.md`, `AGENTS.md`, `README.md`, operational scripts and their existing tests; `samples/*_test.go` provide sample regression fixtures. Loaded content comes from the exact authorized REST reads in phase 4 §5 |
| Normal repair writes | `domain/workflow/service.go:Service.Update`, `WriteFile`; `domain/workflow/library_service.go:Service.LibraryWrite`; `adapter/http/workflow_handler.go:WorkflowHandler.Update`, `WriteFile`; library REST exposure is DEP-PARITY |
| Token coverage, token-command non-goal and one-time plaintext | **UNRESOLVED DEPENDENCY DEP-TOKEN-POLICY:** owner must reconcile the spec before plans can claim all retained tools and no secret output simultaneously; existing source is `adapter/http/token_handler.go:createTokenResponse` and `domain/identity/token_service.go:TokenService.Mint` |

A dependency with an explicit earlier producer task is closed in planning and remains subject to implementation verification before consumption. A proposed symbol without such a producer is not closure. Owner decisions and real operator evidence cannot be supplied by a future task or synthetic fixture; those gates remain open below.

**OPEN HUMAN DECISION DEP-SECRET-OUTPUT:** phase 2 task 3 produces the safe URL mapper, but legacy `GET/PUT /system/settings` still return accepted catalog query tokens verbatim. Owner approval must reconcile safe, equal responses with the legacy REST wire constraint before the split point. Task 5 must compare the entire redacted response and remain red until that decision is implemented; an MCP-only redaction or a masked `catalogUrl` is forbidden.

### Deferred to plans

- Marking the split-point commit, and ordering every task so all phase-5 commits follow it.
- Re-pointing each MCP tool handler at its row's mapper and service, as one task per tool group.
- Removing the subscription manager's construction and wiring from the MCP server and composition root.
- The generator or check for `docs/reference/mcp-response-changes.md`.
- Inventory of agent instructions, skills and docs to update, and the superseded notes.
- The PR template section for per-server findings under neutral labels.
- A stdio MCP test confirming the stdio server path (`main.go:1788`) returns the new shapes.

## 7. Integration seams

- **Changed:** `adapter/mcp` tool handlers (outputs and errors), `adapter/mcp/subscriptions.go` (deleted), the MCP server and composition-root wiring of the subscription manager, the `apiparity` table (subscribe rows removed).
- **Reused:** `apimap`/`apidto`, shared error classification, exact captured-turn results and history, phase-2 fixtures and persistent compatibility rules, and phase-4 `check-refs`. All named implementation dependencies must be verified before this phase begins.
- **Unchanged:** REST routes and responses, `arb`, the dashboard (which never calls MCP), the release pipeline.

## 8. Error handling

- MCP errors carry the REST code, so an agent can branch on it. Messages may differ.
- Calling a removed subscribe tool returns the MCP library's standard unknown-tool error.
- `interactive_send_message`: an overlapping turn → `CONFLICT`; not visible → `NOT_FOUND`; not waiting → the classifier's code for `ErrNotInteractiveWait`; a provider failure → the classifier's code for that failure.
- Rollout: a loaded workflow that can't be repaired without changing its behaviour is escalated to the owner. A non-clean "after" check blocks completion.

## 9. Testing — STRICT TDD (all five categories required)

Write each convergence/repair test first and observe the intended failure against pre-change MCP, then implement minimally and refactor green. Existing REST characterization tests must keep passing.

- **Happy path:** for every non-exempt parity row, MCP's success JSON equals REST's. `interactive_send_message` returns the assistant reply.
- **Success:** the parity test passes with no temporary rows. The dashboard gate passes. Every bundled sample validates and its tests pass. `check-refs` against a fixture server seeded with repaired workflows and `@lib` files exits 0. The release-notes document covers every tool in the frozen key-difference file. The stdio MCP server returns the new shapes.
- **Failure:** not-found, forbidden, invalid-input and conflict fixtures produce the same error code on MCP and REST. The four subscribe tools are absent from the tool list, and calling one fails. Re-adding an MCP tool without a REST route fails the parity test.
- **Error:** an interactive turn failing inside `interactive_send_message` returns a coded MCP error. An overlapping send returns `CONFLICT`. An unexpected service error returns `INTERNAL_ERROR` on both surfaces.
- **Edge case:**
  - settings with a cleared or redacted webhook URL match on both surfaces;
  - non-owner submitter redaction is identical on both surfaces;
  - empty lists match;
  - a session-completing interactive turn returns the completion result;
  - a removed tool name inside a harness-prefixed reference is still caught by `check-refs`;
  - a default that differs between MCP and REST is surfaced by the phase-2 fixtures and blocks convergence until resolved;
  - `check-refs` still finds each removed tool after its active parity row is deleted;
  - a turn that advances the node or is followed immediately by another turn returns its own captured result;
  - same-name private/shared workflows and shadowed library files are both checked; unresolved candidates or incomplete reads block a clean rollout claim;
  - secret-bearing provider errors are sanitized on both surfaces.


## 10. Alignment review provenance and human gates (2026-12-04)

This review uses the product spec’s complete retained-capability coverage, equal answers, preserved access restrictions, no secret echo, and behavior-preserving rollout requirements. Existing-code evidence is `adapter/http/notification_handler.go:notifOwnerID`, `adapter/mcp/tools_system.go:mcpNotifOwnerID`, `adapter/http/server.go:SystemHandler.GetSettings/UpdateSettings`, `adapter/http/workflow_handler.go:WorkflowHandler.Trigger`, `adapter/mcp/tools_layout_test.go`, `cmd/arbitron/layout_mcp_e2e_test.go` and `cmd/arbitron/layout_stdio_protocol_test.go`. Named planned producers above resolve implementation dependency planning, not human decisions. No new owner/operator decision, credentials, production fixture, server inventory or live-run evidence was supplied in this review. Existing “my call” statements in §§2/4.7 are retained historical decisions, not approval of the new contradictions below.

| Open owner decision | Evidence and required resolution |
|---|---|
| `DEP-TOKEN-POLICY` | `adapter/http/token_handler.go:createTokenResponse` includes one-time plaintext; retained token tools conflict with both the token-command non-goal and no-secret-echo. An `OwnerGate` annotation or masking `/plaintext` cannot satisfy the spec. Owner must reconcile the spec before feature completion. |
| `DEP-SECRET-OUTPUT` | Accepted catalog query tokens leak from legacy REST. Decide canonical safe output and the permitted REST compatibility change before the split point; never approve MCP/REST inequality as a passing test. |
| `TEST-CONFLICT: DEP-NOTIF-NO-IDENTITY` | `adapter/mcp/tools_system_authz_test.go:TestMcpNotifOwnerID_NoIdentity_FailsClosed` conflicts with `adapter/http/notification_handler_test.go:TestNotificationHandler_OwnerScoping/no_identity_in_context_yields_nil_OwnerID_(local_mode)`. Preserve both tests and obtain a common authorization contract; identity middleware is not a waiver. |
| `DEP-TRIGGER-PRIORITY` | `adapter/mcp/tools_instance_test.go:TestInstanceTrigger/invalid_priority_value_returns_error` rejects bad priority before storage, while legacy REST can reach its CHECK constraint. Keep the failing parity input and ask the owner to approve canonical validation/code behavior before the split point. |
| Closed planned producer: `DEP-RETAINED-LAYOUT-READ` | Phase 2 task 8 adds canonical `GET /workflows/{name}?result=json`, `domain/layout.WorkflowReadService.Read`, and `apimap.WorkflowRead` for the flat manifest plus existing arrangement summary (no geometry). Phase 5 task 3 injects the same `ds.workflowRead` into MCP and preserves all existing arrangement/fallback/pending/race assertions; legacy REST remains unchanged. No new owner decision is needed to preserve the capability. |
| `DEP-SCAN-SCOPE` | A caller-private plus visible-shared scan cannot prove every user’s private content was checked. Operator supplies complete authorized identity coverage or raises the remaining coverage boundary with the owner. |

Seven human-only rollout obligations remain under `DEP-ROLLOUT`; automation can prepare artifacts but cannot mark these satisfied: **H1** supply the private server inventory and authorized scan identities/scope; **H2** merge/deploy phases 1–4 and install the CLI; **H3** execute and record actual before scans and triage; **H4** apply authorized behavior-preserving loaded workflow/library repairs, assess shared live-read effects, and obtain owner decisions for changed behavior; **H5** merge/deploy phase 5; **H6** execute actual after scans and verify complete authorized coverage with every finding disposed; **H7** tag/publish and link or paste the release-notes artifact into the release body. H4 remains open until actual required repairs and any production validation are known. Live vendor calls, new production fixtures and credentials, if needed, are additional human inputs and must never be replaced by synthetic evidence. Task 11 records these obligations explicitly; task completion is distinct from rollout completion.

All phase-5 plans retain their TDD checkboxes. Any existing-test rewrite described in a plan is a proposal only when it contradicts a retained contract: report `file:TestName` and await the owner’s decision, without editing or deleting that test to manufacture a green gate. Additional fixtures must exercise happy, successful integration, rejected input, unexpected errors, and meaningful edge cases through the existing production producers and roots. Case-name markers, regex guards, generated documents and byte snapshots supplement those assertions; none proves parity or production rollout on its own.
