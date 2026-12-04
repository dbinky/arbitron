# `arb` CLI — Design Phase 5: MCP convergence and rollout

**Spec:** `docs/specs/2026-12-04-arb-cli-spec.md`
**Idea doc (context only):** `docs/ideas/arbitron-cli.md`
**Depends on:** Phases 1–4, all deployed before this phase merges (see §2).
**Cross-phase decisions and package map:** see phase 1, §0.

## 1. Purpose and scope

Make MCP return the same answers as REST, remove the nonfunctional subscribe tools, and complete the rollout repairs. This is the **only breaking phase**: MCP response shapes, MCP error text, settings keys and the tool list all change.

In scope:

- Every MCP tool returns its parity row's `apidto` type, built by `apimap`.
- MCP settings keys become camelCase (for example `catalogUrl`, `teamsWebhookUrl`).
- MCP tool errors carry the shared REST error code.
- `interactive_send_message` stays synchronous and returns the reply.
- Delete the four subscribe tools and `adapter/mcp/subscriptions.go`.
- The per-row shape test: MCP JSON equals REST JSON.
- Repairs: bundled samples, docs, agent operating instructions, and loaded workflows on operator servers.
- `docs/reference/mcp-response-changes.md`, the release-notes source.
- The rollout gate: the split point, the "before" check, and the "after" check.

Out of scope: any change to REST, `arb` behaviour, or the release pipeline.

## 2. Split point and gate (required ordering)

The branch is built in order and ends in one PR, but it is **merged and deployed in two steps**.

1. **Split point.** The last phase-4 commit. **Every phase-5 commit comes after every phase 1–4 commit on the branch.** The plan stage must order tasks so that no phase-5 change (MCP shapes, subscribe removal, MCP error codes, phase-5 docs) lands before the split point, and must mark the split-point commit so the first-step PR can be cut from it.
2. **Step one.** A PR of the branch up to the split point is merged and deployed. Phases 1–4 are additive, so existing MCP clients and loaded workflows keep working.
3. **"Before" check.** For each operator server, the operator runs `arb workflow check-refs`, supplying that server with `--server` or `ARB_SERVER`. **The operator server list is never committed.** No hostname, port or address appears in the repo or in the PR. The phase-5 PR records each server's findings under a neutral label ("server A", "server B", ...), never by address.
4. **Pre-deploy repairs (my call).** Where a repair also works on the phase-4 build, apply it through the normal workflow update path **before** phase 5 deploys, so there is no breakage window. An example is moving an agent prompt from the subscribe tools to `arb instance watch`. Each repair must preserve the workflow's intended behaviour.
5. **Step two.** The rest of the branch (phase 5) merges, with the "before" findings in its PR, and deploys.
6. **Remaining repairs,** through the normal workflow update path. A repair that cannot be made without changing a workflow's behaviour is **raised with the owner**, not made.
7. **"After" check.** `arb workflow check-refs` must come back **clean** on every operator server. The result is recorded in the PR under the same neutral labels.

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

Every retained tool builds its result with the same `apimap` mapper as its parity row's REST handler, and returns the resulting `apidto` value. Redactions are therefore identical by construction. Tool handlers that still read repositories directly, or apply authorization themselves, are re-pointed at the service logic phase 2 moved (the audit admin check, the interactive history read, the `@lib` scope rules). Tool descriptions change only where a shape or behaviour changed.

### 4.2 MCP error codes

A tool failure is reported as an MCP tool error whose text is a JSON object: `error` with `code` and `message`. The code comes from the phase-1 classifier, so it equals the code REST returns for the same failure. The message may differ. Nothing beyond this is added.

### 4.3 `interactive_send_message` returns the reply

It remains synchronous (`HandleMessage`). After the turn completes, it reads the conversation through the conversation-handler history read added in phase 2 (the same one the REST history route uses), and returns the completed reply. If the turn ended the session, it returns the session-completion result. Errors follow §4.2; an overlapping turn reports `CONFLICT`.

### 4.4 Remove the subscribe tools

Delete `instance_subscribe`, `instance_unsubscribe`, `system_subscribe`, `system_unsubscribe`, `adapter/mcp/subscriptions.go`, and its construction and wiring. Delete their four temporary parity rows. Afterwards, the parity test fails if any MCP tool lacks a REST route.

### 4.5 Shape test (replaces the key-difference guard)

The phase-2 per-row harness now asserts, for every non-exempt row:

- **Success fixtures:** MCP JSON equals REST JSON (compared as parsed JSON, not byte for byte).
- **Failure fixtures** (not found, forbidden, invalid, conflict): MCP's error code equals REST's.

The key-difference guard is retired. The **key-difference file is frozen**, not deleted: it remains the embedded rule source for `check-refs` and the source for the release-notes document.

If a row shows that MCP and REST differ in a **default** (for example a list's default limit), the difference is raised with the owner, not silently changed (spec: unclear differences are escalated).

### 4.6 Release-notes document

`docs/reference/mcp-response-changes.md`, committed. It is generated from:

- the frozen key-difference file (per tool: old keys → new shape);
- the removal of the four subscribe tools (use `arb instance watch` / `arb system watch` instead);
- the new MCP error shape (§4.2);
- the `interactive_send_message` reply change (§4.3);
- the settings key rename to camelCase.

A test checks that the document covers every tool in the key-difference file, so it can't silently drift. **The release pipeline is not changed.** `release.yml` sets no release body, and the operator links or pastes this document into the release body when tagging.

### 4.7 Repairs

- **Bundled samples (`samples/**`):** search for the removed tool names and the frozen old keys, fix any hits (an agent template that tells an agent to call an MCP tool is rewritten to use `arb`), and run every sample's tests.
- **Agent operating instructions:** `plugin/skills/workflow-running.md` (currently lists the subscribe tools), the MCP section of AGENTS.md and its `@lib` access notes, and any skill, goal statement or orchestrator instruction in this repo that tells an agent to use the Arbitron MCP tools. They get the `arb` equivalent. MCP stays documented as supported.
- **README:** the changed MCP shapes, the removed subscribe tools, and a link to the release-notes document.
- **Specs and designs** that describe the subscribe tools as working get a short "superseded" note pointing at the release-notes document. Historical text is not rewritten **(my call)**.
- **Loaded workflows on operator servers:** driven by the "before" findings (§2), through the normal workflow update path only, never by editing files by hand, and preserving behaviour.

### 4.8 Public-repo rule

Nothing committed in this phase, including the PR text, names an operator server, hostname, port, address, or person. Findings are recorded under neutral server labels.

## 5. Data flow

```
MCP tool call → handler → same service method as REST → apimap → apidto → MarshalResult
             error → classifier → tool error {"error":{"code","message"}}
interactive_send_message → HandleMessage (sync) → history read → reply result
Rollout:
  split point → deploy phases 1–4 → check-refs per server (operator-supplied --server)
  → findings in PR (neutral labels) → pre-deploy repairs → deploy phase 5
  → remaining repairs → check-refs per server must be clean
```

## 6. Data Provenance

| Input | Producer that feeds it in production |
|---|---|
| MCP success results | `adapter/apimap` mappers → `adapter/apidto` types (phase 1), over the services the tools already call (`adapter/mcp/deps.go`) |
| MCP error codes | Phase-1 error classifier in `adapter/apimap` |
| `interactive_send_message` reply | `engine.ConversationHandler.HandleMessage`, then the phase-2 history read |
| Shape-test fixtures | Phase-2 per-row harness in `cmd/arbitron` tests (`initStartedDomain`, `ds.httpDeps()`, `ds.mcpDeps()`) |
| Release-notes content | Frozen key-difference file in `adapter/apiparity` (phase 2), plus this phase's subscribe removal, error shape, reply change and settings keys |
| Release-notes location | **RESOLVED:** committed `docs/reference/mcp-response-changes.md`. The operator links or pastes it into the GitHub release body when tagging; `release.yml` is unchanged (it sets no body today) |
| Operator server list for the gate | **RESOLVED (by design):** supplied by the operator at run time via `--server` / `ARB_SERVER`. It is never committed, and findings are recorded under neutral labels |
| "Before" and "after" findings | `arb workflow check-refs` (phase 4), run by the operator against each server |
| Sample repairs | Search over `samples/**` for the removed tool names and the frozen old keys, then each sample's tests (`samples/*_test.go`) |

There are no unresolved dependencies.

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
- **Reused:** the `apimap` and `apidto` types, the classifier, the conversation-handler history read, the phase-2 harness, and phase-4 `check-refs`.
- **Unchanged:** REST routes and responses, `arb`, the dashboard (which never calls MCP), the release pipeline.

## 8. Error handling

- MCP errors carry the REST code, so an agent can branch on it. Messages may differ.
- Calling a removed subscribe tool returns the MCP library's standard unknown-tool error.
- `interactive_send_message`: an overlapping turn → `CONFLICT`; not visible → `NOT_FOUND`; not waiting → the classifier's code for `ErrNotInteractiveWait`; a provider failure → the classifier's code for that failure.
- Rollout: a loaded workflow that can't be repaired without changing its behaviour is escalated to the owner. A non-clean "after" check blocks completion.

## 9. Testing — STRICT TDD (all five categories required)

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
  - a default that differs between MCP and REST is surfaced by the shape test rather than tolerated.
