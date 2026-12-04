# `arb` CLI — Design Phase 4: Watch, interactive, reference check, distribution, docs

**Spec:** `docs/specs/2026-12-04-arb-cli-spec.md`
**Idea doc (context only):** `docs/ideas/arbitron-cli.md`
**Depends on:** Phases 1–3 (in particular phase 2's accept-then-run interactive route, the `interactive.error` bus event, `@lib` REST routes and the key-difference file; and phase 3's command table, runner and exit-code contract).
**Cross-phase decisions and package map:** see phase 1, §0.

## 1. Purpose and scope

Complete `arb` with the commands that do more than one request/response: live watching, the waiting interactive send, and the read-only reference check. Ship `arb` alongside the server, prove end to end that it is wired and fed, and make `arb` the recommended path in docs and scripts. This is the last **non-breaking** phase. The last commit of this phase is the **split point** that phase 5's gate depends on.

In scope:

- `arb instance watch`, `arb system watch` (CLI-only, tied to the websocket exemption rows).
- `arb interactive send`, which waits by default, plus `--no-wait` and `--timeout` (composite, tied to the `interactive_send_message` row; removes phase 3's temporary parity allowance).
- `arb workflow check-refs` (CLI-only).
- Exit codes 7 and 8.
- The websocket half of `adapter/restclient`.
- `make dist`, the release workflow's artifacts, and `install.sh` deliver `arb` beside `arbitron`.
- `scripts/arb/install-lib.sh` writes `@lib` through complete REST or `arb` instead of `/mcp`, preserving its existing bounds and input contract.
- Docs present `arb` as the recommended path for agents and scripts, **without claiming MCP has changed**. Until phase 5 lands, MCP still has the subscribe tools and the old shapes.
- The root end-to-end test.

Out of scope for this phase: any MCP change (phase 5), and any server change.

## 2. Existing architecture this phase extends

- Instance websocket: `GET /api/v1/instances/{id}/ws` (`adapter/http/stream_handler.go:116`). It authorizes before upgrading (a plain 404 for runs the caller can't see), and supports `?subtree=1` (`stream_handler.go:141`), where events carry their source instance id.
- System websocket: `GET /api/v1/ws` (`adapter/http/system_stream_handler.go`). It streams events visible to the caller.
- Event envelopes: bare `engine.Event` (`domain/engine/ports.go:Event`) has `type`, `timestamp`, `data`; subtree frames add `sourceInstanceId` (`adapter/http/stream_subtree.go:subtreeWSFrame`); system frames add `instanceId` (`adapter/http/system_stream_handler.go:systemWSEnvelope`). Preserve these distinctions. End-of-run types are `instance.completed`, `instance.failed` and `instance.cancelled` (`ports.go:287-289`). Interactive types are `interactive.message`, `interactive.token`, `interactive.ended`, `interactive.history` and `interactive.error` (`ports.go:292-296`).
- Assistant replies are published as `interactive.message` with role `assistant`, and session completion as `interactive.ended` (`domain/engine/conversation.go`). Phase 2 adds `interactive.error` on the bus for failures of a detached turn.
- Distribution:
  - `Makefile` `dist` cross-compiles `arbitron_<version>_<os>_<arch>` into `dist/` and writes `SHA256SUMS`.
  - `release` signs the checksums.
  - `.github/workflows/release.yml` publishes the artifacts.
  - `install.sh` installs into the directory given by its bin-directory helper.
  - Installer and release tests live under `tests/install` and `tests/release` (bats).
- `scripts/arb/install-lib.sh` posts to `<base-url>/mcp` with curl to write `@lib` files. Its tests live under `tests/arb`.
- Agent-facing docs that mention the Arbitron MCP tools include `README.md`, `AGENTS.md`, `plugin/skills/workflow-running.md` (the only file in the repo that lists the subscribe tools), and the method idea doc's §4.4.
- Root-test pattern: `cmd/arbitron` e2e tests boot the real stack with `initStartedDomain` and serve `NewRouterFromDeps(ds.httpDeps())` via `httptest` (for example `graph_state_e2e_test.go`). Interactive e2e tests point an `openrouter` or `anthropic-api` connection at an `httptest` fake upstream (`cmd/arbitron/model_pins_interactive_http_midstream_wiring_test.go`).

## 3. Components

### 3.1 `adapter/restclient` — websocket support

It opens instance (optionally subtree) and system websockets using the normalized base URL and validated TLS transport already produced by the HTTP client constructor, plus the same optional token. It never rebuilds trust from raw config; an injected transport plus extra CA must work identically for both protocols. It yields decoded event envelopes and reports closure and errors to the caller. It does not reconnect; the commands own the reconnect policy.

### 3.2 `arb instance watch <id>` (CLI-only)

1. Open the instance websocket (with `?subtree=1` when `--subtree` is given), then `GET /instances/{id}`. Opening the socket is not a subscription-ready acknowledgment: the existing non-subtree handler subscribes after upgrading. Buffer frames while reading the snapshot, then reconcile state periodically so a missed terminal event cannot hang the watch.
2. If the run is already finished, print its final state as one line and exit 0 (completed) or 7 (failed or cancelled).
3. Otherwise print each event as one line of NDJSON until the watched run finishes: `instance.completed` → 0; `instance.failed` or `instance.cancelled` → 7. Also handle the server's existing `state_changed` terminal frame and a terminal snapshot. With `--subtree`, identify the source through `sourceInstanceId`; a child's terminal event never ends the watch. The server may keep a subtree stream open until all descendants are inactive, but the CLI ends when its watched root finishes. On `subtree.inactive` or normal closure, re-read the watched root rather than assuming a transport failure. An already-terminal root still reports immediately.
4. `--timeout <duration>` → exit 8. Validate a positive duration before network I/O, and apply one deadline to connection setup, snapshots, waiting and reconnection delays. Omission means no watch deadline.

Lines that `arb` writes itself use the same envelope as server events, with `arb.`-prefixed types **(my call)**: `arb.state` (a snapshot from `GET /instances/{id}`) and `arb.reconnecting`.

### 3.3 `arb system watch` (CLI-only)

It prints each event admitted by the existing system-stream visibility predicate as one NDJSON line, until interrupted (exit 0). `SystemStreamHandler.canSee` currently admits all events for admins and only owned-instance events for other users; do not silently widen it to the broader public/department `Engine.GetInstance` visibility rule. Any requested permission change is raised with the owner.

### 3.4 Reconnection (both watch commands)

When a live connection drops, `arb` makes **three reconnection attempts with increasing delays** (1 s, 2 s, 4 s, **my call**), emitting `arb.reconnecting` before each. After reconnecting, `instance watch` fetches the instance again, so a run that finished during the gap is still detected and reported. Periodic snapshot reconciliation also covers a dropped bus event without a socket disconnect. Authentication/not-found/refusal during upgrade is classified by HTTP status, not retried as a dropped live connection. Events emitted during the gap are not replayed, because the server keeps no replay buffer. If all three attempts fail, exit 6, naming the server URL.

### 3.5 `arb interactive send <id> <message>` (composite)

1. Validate input and timeout locally. With `--no-wait`, POST directly without requiring a websocket, validate the exact 202 receipt (`accepted`, requested `instanceId`, nonempty `turnId`), print its original JSON, and exit 0 after acceptance.
2. For default waiting, open the websocket before posting as a latency optimization, then `POST /instances/{id}/interact/messages`. A refusal follows phase 3: 404 → 3, 403 → 4, 409 → 5. Never automatically repost after a connection failure: acceptance may already have occurred.
3. Validate the same receipt identity in waiting mode. Record the accepted `turnId` from the phase-2 receipt and fetch `GET /instances/{id}/interact/turns/{turnId}` immediately. Live events only wake this read sooner; no event, even an assistant message, proves which send completed. Ignore token events and unrelated turns/sessions. Poll the correlated result at a bounded interval as well, since a live event can be missed without disconnecting.
4. Print the canonical completed-result JSON supplied by REST (reply or session-completion result), then exit 0. History remains separately available through `arb interactive history`. Do not reread whichever node happens to be current after completion.
5. A recorded turn failure follows its coded server status; an unexpected provider/server failure → 6. A run failed/cancelled before its turn completed → 7. If a successful reply was already recorded, it wins over a later run transition. `--timeout` → 8, with a single positive-duration deadline covering setup, receipt, result reads and reconnection delays. `arb` never cancels the accepted turn.
6. Reconnect under §3.4 and re-read the same turn result after each gap. A missed `interactive.error` is recovered from the recorded failure. A prompt completed immediately after acceptance, a subsequent user's reply and a node transition must not change the selected result.

The receipt/result contract has named producers: phase 2 tasks 10 (SQLite/port), 11 (turn service), and 12 (REST routes plus root lifetime). Those tasks must pass before phase 4 task 4 starts; the existing event/history APIs alone are insufficient.

### 3.6 `arb workflow check-refs` (CLI-only, read-only)

- **Reads through REST only:**
  - every visible loaded workflow definition and supporting file, using the phase-2 explicit pagination contract and exact scope identity (DEP-PAGING, DEP-SCAN-SCOPE). Current `GET /workflows` is unpaged: do not loop over ignored offsets. A manifest is read explicitly even if absent from the supporting-file list;
  - each workflow's file list and contents in its exact private/shared scope, including a shared workflow shadowed by a private one;
  - the `@lib` listing and every private and shared `@lib` file, through phase 2's routes.
- **Rules** come from data embedded in `adapter/apiparity`:
  - **removed tools:** the persistent historical removed-tool list (DEP-CHECK-RULES), independent of active parity rows, matched in bare and harness-prefixed forms (for example with an `mcp__arbitron__` prefix);
  - **obsolete fields and response semantics:** the frozen compatibility rules (DEP-CHECK-RULES). Scan across each workflow's manifest/prompts/scripts and referenced library content; an obsolete key without a tool name in the same file is a candidate finding requiring review, not silently discarded. Mark uncertain matches so operators can distinguish confirmed references from candidates. Value/envelope changes, such as an old synchronous-send acknowledgment, are also reviewed; key-only comparison cannot detect them.
- **Output:** one NDJSON finding per line. Each identifies workflow name/scope or `@lib` scope, file, line, kind (`removed_tool`, `obsolete_field` or `changed_response`), related tool when known, confidence, and a secret-safe matched token. Never echo full source lines or secret-bearing content, including arbitrary harness prefixes: emitted tool tokens are the known bare rule identifiers. Scan metadata on stderr is JSON, not progress prose.
- **Exit:** 0 when clean, **5** when there are findings (my call; a validation-style outcome, distinct from the error codes 3, 4 and 6). Other errors follow the phase-3 contract.
- Optional `--dispositions <file|->` consumes an operator-authored JSON record with a nonempty reason for each reviewed candidate. It suppresses only exact candidate keys (kind/workflow/scope/file/tool/token), reports the disposition count, and can never hide confirmed findings. Phase 4 task 5 owns its failing-test/run/implement/run/commit cycle.
- It performs no writes. Repairs go through the normal workflow/content update path (phase 5). Successful reads must have the required envelope, file identity, explicit exact scope and content (empty content is valid); null/empty/wrong envelopes are scan errors. Report scanned scope and coverage as JSON on stderr; exit 0 means the authorized local-mode scope was fully scanned with no findings. Missing reads, ambiguous scope, incomplete pagination and scan gaps are errors, never a clean result. Existing services list only the caller's private and visible shared content, even for admins; do not claim to inspect every other user's private workflow or library. If an operator requires that broader scope, escalate under DEP-SCAN-SCOPE without expanding permissions.
- **Version handshake:** normal, with no exemption. The "before" run targets the deployed additive build and the "after" run targets the deployed phase-5 build, which have `apiVersion` and the `@lib` routes.
- **Server selection:** the standard phase-3 rules (`--server` or `ARB_SERVER`). The operator supplies each server at run time. No server list is ever committed.

### 3.7 Signals (my call)

Ctrl-C ends `system watch` with exit 0, its normal end. It ends `instance watch` and the waiting `interactive send` with exit 130, the shell convention; the run or turn continues on the server.

### 3.8 Distribution

- `make dist` also builds `arb_<version>_<os>_<arch>` for the same platforms as `arbitron`, with the same ldflags (build-info targets from phase 1). `SHA256SUMS` covers both binaries, and the existing signing in `make release` covers it unchanged.
- `.github/workflows/release.yml` publishes and re-downloads/verifies the `arb` artifacts with the existing ones. Update `.github/workflows/build.yml` and operational artifact consumers when they deliver the server/CLI pair; inventory canary/upgrade scripts, checksum selection and artifact-count assertions. The release body is unchanged.
- `install.sh` installs `arb` into the same bin directory as `arbitron`, for both shared and per-user layouts, and upgrades it the same way. Fetch and verify both artifacts before replacing either installed binary; a missing or failed CLI download must not leave a new server paired with a stale CLI. Cover supported macOS/Linux architectures, fresh installs, upgrades and uninstall paths.

### 3.9 Scripts

`scripts/arb/install-lib.sh` writes `@lib` through phase 2's REST file routes, directly or through `arb`, instead of posting to `/mcp`. Preserve the existing `ARBITRON_TOKEN` environment input by mapping it to `ARB_TOKEN` only in the subprocess environment (never argv). Keep its existing trusted-root/ref-pinning, explicit private library scope, dry-run, no curlrc, no redirects, bounded network time, failure handling and exit behavior. If the CLI transport cannot enforce the existing time bound, use the complete REST route with the script's existing safe curl settings instead of claiming the bound exists. Any other script in this repo that posts to `/mcp` moves the same way.

### 3.10 Docs (non-breaking wording)

README, AGENTS.md, `plugin/skills/workflow-running.md`, `docs/install/`, and the method idea doc's §4.4 pointer:

- describe `arb`: install, server selection, scripting contract, exit codes, watch and interactive;
- present it as the **recommended** path for agents and scripts;
- keep MCP documented as supported.

They make **no claim** that MCP shapes changed or that the subscribe tools are gone. Phase 5 makes those edits.

### 3.11 Root end-to-end test

It lives in `cmd/arbitron` tests and proves that `arb` is wired and fed, not just compiled:

- Boot the real local-mode stack with `initStartedDomain`, including `Start`, so the lifetime context reaches the conversation handler, and serve the full router over a real listener.
- Start an `httptest` fake upstream that speaks the chosen chat provider's streaming protocol.
- **Build the real `arb` binary and run it as a subprocess with a clean environment** (temporary `HOME`, no config file, `ARB_SERVER` pointing at the listener) **(my call)**.
- Through `arb` only:
  1. create a connection pointing at the fake upstream (secret through `--api-key-file -`);
  2. create a profile;
  3. create and validate a workflow with an `interactive_llm` node;
  4. write and read a workflow file and an `@lib` file;
  5. trigger the workflow with `--quiet`;
  6. `interactive send` an answer and receive the reply;
  7. `instance watch` to completion (exit 0);
  8. read the trace and variables;
  9. exercise pause/resume on a separate controllably running fixture, retry on a deliberately failed fixture, and rerun on a terminal fixture (not all on the already-completed run);
  10. manage a schedule;
  11. run `workflow check-refs`;
  12. retry automatic workflow and instance layout through the retained commands, using valid expected revisions and a controlled retryable layout fixture. These operations cannot be exempted as dashboard reads.

## 4. Data flow

```
instance watch:
  open WS /instances/{id}/ws[?subtree=1] → GET /instances/{id}
    terminal? → arb.state line → exit 0|7
    else stream events → own end event → exit 0|7 ; --timeout → 8
    drop → 3× reconnect (1s,2s,4s) + re-GET → else exit 6

interactive send:
  --no-wait: POST /interact/messages → print 202 receipt → exit 0
  default: open WS /instances/{id}/ws → POST /interact/messages
    refused → exit 3|4|5
    202 {turnId} → GET /interact/turns/{turnId} (events wake reads; poll also)
      completed → canonical reply/completion JSON → 0
      recorded failure → mapped exit ; run failed/cancelled before result → 7 ; timeout → 8

check-refs:
  phase-2 paged workflow list → exact scope + definition + supporting files
  @lib list → private + shared reads
  scan with persistent embedded compatibility rules (tools + fields + semantics) → NDJSON findings → exit 0|5
```

## 5. Data Provenance

| Leaf input | Existing producer (`file:symbol`) or explicit dependency |
|---|---|
| Instance stream and terminal snapshot | `adapter/http/stream_handler.go:StreamHandler.HandleWebSocket`, `isTerminalState`, `isTerminalEvent`; `domain/engine/engine.go:Engine.GetInstance` via `adapter/http/instance_handler.go:InstanceHandler.Get`. The WS emits `state_changed` for an already-terminal run |
| Child-event identity and subtree end | `adapter/http/stream_subtree.go:subtreeWSFrame`, `StreamHandler.handleSubtree`, `SubtreeInactiveEventType`; source key is `sourceInstanceId`, not the system stream's `instanceId` |
| System events and visibility | `adapter/http/system_stream_handler.go:SystemStreamHandler.HandleWebSocket`, `canSee`, `systemWSEnvelope` |
| Event type, timestamp, data | `domain/engine/ports.go:Event`, `EventBus`; existing terminal and interactive event constants in that file |
| Existing assistant/session-completion content | `domain/engine/conversation.go:publishInteractiveMessage`, `conversationHandler.handleNormalResponse`, `handleSessionCompletion`, `completeSession`, `completeGroupSession`; these are not accepted-turn receipts |
| Accepted-turn ID, exact completed result, post-acceptance failure and history | **PLANNED PRODUCERS DEP-INTERACTIVE:** phase 2 tasks 10–12 create the store, correlated turn service, authorized routes, detached errors and lifetime wiring. The current event/history APIs cannot guarantee the behavior in §3.5 |
| JSON response types, REST registry, health and client | **PLANNED PRODUCERS DEP-SHARED / DEP-PARITY / DEP-CLI:** phase 1 tasks 1,3,4 create DTO/buildinfo; phase 2 tasks 1,3–13 create health/routes/registry; phase 3 tasks 1–11 create the wired client and command tree. Original handler/domain sources are inventoried in those phases; no proposed package is an existing source |
| Workflow definitions and supporting bytes | `domain/workflow/service.go:Service.List`, `Load`, `ListFiles`; `adapter/http/workflow_handler.go:WorkflowHandler.List`, `Get`, `ListFiles`, `ReadFile`; `adapter/filesystem/file_reader.go:FileReaderAdapter.ReadFile` |
| Complete page windows and exact-scope workflow reads | **PLANNED PRODUCERS DEP-PAGING / exact-scope DEP-SCAN-SCOPE:** phase 2 task 2 supplies real windows; task 8 supplies service-authorized LoadExact/ListFilesExact/ReadFileExact and FileContent identity/scope. Omitted file-list windows return every file. **RESOLVED OWNER DECISION DEP-SCAN-SCOPE (2026-12-04, option A):** the caller-visible scope is sufficient; in local mode (the supported target and the operator's deployment) it is complete coverage. No cross-user enumeration is built or planned; `check-refs` states the boundary on stderr |
| Private/shared library content | `domain/workflow/library_service.go:Service.LibraryList`, `LibraryRead` are existing sources. REST exposure is DEP-PARITY; list/read are the caller's own private plus shared library, not all users' private libraries |
| Removed names, obsolete fields and semantic rules | Existing evidence `adapter/mcp/tools_streaming.go:RegisterStreamingTools`, old MCP results and current REST projections. **PLANNED PRODUCER DEP-CHECK-RULES:** phase 2 task 13 embeds historical removed_tools.json and frozen compat_rules.json, independent of active rows; tasks 14–15 verify them. Phase 4 task 5 consumes every rule and fails closed on unrecognized kinds |
| Server, timeouts, signals and message/content input | Operator argv/environment/config and OS interrupt. Readers/config/root are phase 3 tasks 3–5/10; websocket transport is phase 4 task 1; shared deadlines/clocks/session/reconnect are task 2, consumed by tasks 3–5; phase 3 §5 traces server/TLS/token sources |
| Release platform/version/checksums | `Makefile:DIST_PLATFORMS`, `DIST_LDFLAGS`, `dist`, `release`; `.github/workflows/release.yml` build/upload/verify-release steps and `.github/workflows/build.yml` artifact build. `arb` build/publish/verify outputs are new DEP-CLI distribution tasks |
| Install location, download and upgrade behavior | `install.sh:layout_bin`, `fetch_binary_to`, `download_binary`, `install_binary_system`, `run_upgrade`, `upgrade_shared`; pair installation is new phase-4 work, not a current installer capability |
| Library migration inputs and compatibility behavior | `scripts/arb/install-lib.sh:BASE_URL`, `LIB_DIR`, `FROM_REF`, `srcgit`, `TOOLS`, and `ARBITRON_TOKEN`; existing script is the behavior baseline, not an existing REST/CLI writer |
| Root-test stack and fake streaming provider | `cmd/arbitron/started_domain_test.go:initStartedDomain`; `cmd/arbitron/main.go:domainStack.httpDeps`; `cmd/arbitron/model_pins_interactive_http_midstream_wiring_test.go:TestModelPinsWiringInteractiveHTTPContinuationMidStreamEvidence`. New subprocess harness and fixtures are DEP-CLI |
| Operator server inventory and actual before/after findings | **OPERATOR FOLLOW-UP DEP-ROLLOUT (owner decision 2026-12-04):** runtime-supplied server selections stay private; running and recording the per-server checks is operator follow-up in phase 5 task 11, not an implementation step |
| Token coverage and plaintext output | **RESOLVED OWNER DECISION DEP-TOKEN-POLICY (2026-12-04):** token tools are permanently CLI-excluded (spec non-goal); no token command exists (phase 3 task 8 `TestNoTokenCommands`, phase 3 task 11 arb column) and the CLI never prints a token |

Every software input has a named producer task. Those tasks remain future implementation work; the owner decisions are resolved (README "Resolved owner decisions") and operator-only work is listed as operator follow-up.

**RESOLVED OWNER DECISION DEP-SECRET-OUTPUT (2026-12-04, option A):** GET/PUT `/api/v1/system/settings` return `catalogUrl` redacted by `apimap.SystemSettings` (phase 2 task 3); the CLI prints the server's redacted value.

**DEP-DEV-TOOLING-REFRESH — operator follow-up (owner decision 2026-12-04):** phase 4 task 6 changes the dev artifact file set and verifies the repo tooling with its bats suites. Refreshing the dev host's installed tooling (`deploy/dev/arbdev.sh install-timer` from an updated checkout) is listed under that task's "Operator follow-up (not for implementation)"; it is not an implementation step.

**Authorized test migrations:** phase 4 tasks 6–8 already specify exact release checksum/file-set, installer-pair and script-transport fixture replacements. Their named audits preserve the old security/error invariants under the requested behavior; unrelated retained-test contradictions must be surfaced instead of silently changed.

### Deferred to plans

- Extending the `Makefile` `dist` loop and the `SHA256SUMS` glob to cover `arb_*`, plus the matching `tests/release` bats updates.
- `.github/workflows/release.yml` artifact list and count. Also `installers.yml` if it checks artifacts.
- `install.sh` changes and the `tests/install` bats cases, covering both shared and per-user layouts and upgrade.
- Rewriting `install-lib.sh` and its `tests/arb` cases. Inventory of any other script that posts to `/mcp`.
- The exact doc edits per file, within the non-breaking wording rule.
- Finding format field names for `check-refs`, pinned by a golden test.
- Which chat provider the root test's fake upstream speaks, and the subprocess build helper.
- Removing phase 3's temporary parity allowance for `interactive_send_message`.

## 6. Integration seams

- **Consumes:** existing websockets, phase-2 interactive and `@lib` routes, the `interactive.error` bus event, and `apiparity` data; phase-3 runner, output and exit-code contract.
- **Extends:** `adapter/restclient` (websockets), `adapter/arbcli` (composite and CLI-only commands), `Makefile`, release/build workflows and artifact consumers, `install.sh`, `install-lib.sh`, docs.
- **No server code changes.**

## 7. Error handling

- A watched run that fails or is cancelled → 7. A timeout → 8. An unrecoverable connection drop → 6, after three reconnect attempts. An unknown or invisible instance → 3, from the websocket's pre-upgrade 404 or the GET.
- An interactive refusal → 3, 4 or 5. A recorded post-acceptance error uses its stable classification; unexpected provider/server failure → 6. Run failed/cancelled before reply completion → 7. Timeout → 8. Read the exact turn result before interpreting a run-terminal event; a later run failure does not erase an already-completed reply. The turn is never cancelled by `arb`.
- `check-refs` findings → 5. Read errors follow the phase-3 contract. A file that can't be read is reported as an error, not silently skipped.
- Interrupts → 0 for `system watch`, 130 for the others.

## 8. Testing — STRICT TDD (all five categories required)

For each behavior, write a failing test and observe the intended failure before implementation; implement minimally, then refactor green. Shell/release changes use failing bats fixtures before edits.

- **Happy path:** `instance watch` on a run that completes prints events and exits 0. `interactive send` prints the assistant reply and exits 0. `check-refs` on a clean server leaves stdout empty and exits 0 (scope metadata is JSON on stderr). `make dist` produces `arb` and `arbitron` artifacts, with both in `SHA256SUMS`. `install.sh` installs both (bats).
- **Success:** `--subtree` includes child events and ends when the watched parent is terminal, including snapshot/`state_changed` reconciliation. `--no-wait` returns right after the 202. `system watch` streams visible events. `install-lib.sh` writes `@lib` through REST. The root test passes, with the real `arb` binary in a clean environment, including both layout retries. Removed-tool rules still detect all four tools after phase 5 deletes their active parity rows.
- **Failure:** a failed run → 7, and a cancelled run → 7. Seeded workflows and `@lib` files that name a subscribe tool or an obsolete key of a named tool produce findings and exit 5. An overlapping send → 5. An unknown instance → 3.
- **Error:** a dropped websocket produces three `arb.reconnecting` lines with increasing delays, then exit 6 naming the URL. An `interactive.error` after acceptance → 6. A server that is down at start → 6. An unreadable file during the check is reported, not skipped.
- **Edge case:**
  - an already-finished run prints one `arb.state` line and exits immediately with 0 or 7;
  - `--timeout` → 8;
  - a reply arriving before socket subscription is ready is recovered from its exact turn result;
  - `interactive.ended` arrives instead of a message;
  - a run that finishes during a reconnect gap is detected by the re-fetch;
  - Ctrl-C exit codes;
  - both `@lib` scopes are scanned;
  - a candidate obsolete key whose tool is named in a different file remains visible for review;
  - real pagination terminates without repeated first pages; private/shared same-name workflows and both library scopes are scanned; a failed exact-scope read cannot yield exit 0;
  - interactive token events and unrelated replies are ignored;
  - result selection survives node advancement, back-to-back turns, group-session changes and missed failure events;
  - a dropped terminal event is recovered by periodic state reconciliation;
  - `--no-wait` does not open a socket; invalid deadlines perform no mutation, while expiry after acceptance never cancels the server turn;
  - partial download/checksum failures preserve the installed binary pair;
  - script migration preserves `ARBITRON_TOKEN`, private scope, trusted refs, dry-run and network bounds;
  - websocket handshakes use the same additional CA and environment token as HTTP without leaking credentials, and preserve existing stream visibility.
