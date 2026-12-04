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
- `scripts/arb/install-lib.sh` writes `@lib` through `arb` and REST instead of `/mcp`.
- Docs present `arb` as the recommended path for agents and scripts, **without claiming MCP has changed**. Until phase 5 lands, MCP still has the subscribe tools and the old shapes.
- The root end-to-end test.

Out of scope for this phase: any MCP change (phase 5), and any server change.

## 2. Existing architecture this phase extends

- Instance websocket: `GET /api/v1/instances/{id}/ws` (`adapter/http/stream_handler.go:116`). It authorizes before upgrading (a plain 404 for runs the caller can't see), and supports `?subtree=1` (`stream_handler.go:141`), where events carry their source instance id.
- System websocket: `GET /api/v1/ws` (`adapter/http/system_stream_handler.go`). It streams events visible to the caller.
- Event envelope: `engine.Event` with `type`, `timestamp`, `data` (`domain/engine/ports.go:301-303`). End-of-run types are `instance.completed`, `instance.failed` and `instance.cancelled` (`ports.go:287-289`). Interactive types are `interactive.message`, `interactive.token`, `interactive.ended`, `interactive.history` and `interactive.error` (`ports.go:292-296`).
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

It opens instance (optionally subtree) and system websockets with the same base URL, TLS settings and optional token as HTTP. It yields decoded event envelopes and reports closure and errors to the caller. It does not reconnect; the commands own the reconnect policy.

### 3.2 `arb instance watch <id>` (CLI-only)

1. **Open the instance websocket first** (with `?subtree=1` when `--subtree` is given), then `GET /instances/{id}`.
2. If the run is already finished, print its final state as one line and exit 0 (completed) or 7 (failed or cancelled).
3. Otherwise print each event as one line of NDJSON until the run's own end event: `instance.completed` → 0; `instance.failed` or `instance.cancelled` → 7. With `--subtree`, child events are printed, but only the watched run's own end event ends the watch.
4. `--timeout <duration>` → exit 8.

Lines that `arb` writes itself use the same envelope as server events, with `arb.`-prefixed types **(my call)**: `arb.state` (a snapshot from `GET /instances/{id}`) and `arb.reconnecting`.

### 3.3 `arb system watch` (CLI-only)

It prints each event visible to the caller as one NDJSON line, until interrupted (exit 0).

### 3.4 Reconnection (both watch commands)

When a live connection drops, `arb` makes **three reconnection attempts with increasing delays** (1 s, 2 s, 4 s, **my call**), emitting `arb.reconnecting` before each. After reconnecting, `instance watch` fetches the instance again, so a run that finished during the gap is still detected and reported. Events emitted during the gap are not replayed, because the server keeps no replay buffer. If all three attempts fail, exit 6, naming the server URL.

### 3.5 `arb interactive send <id> <message>` (composite)

1. **Open the instance websocket before posting** (required). This guarantees the reply cannot arrive before `arb` is listening.
2. `POST /instances/{id}/interact/messages`. A refusal is handled as in phase 3: 404 → 3, 403 → 4, 409 (turn in progress) → 5.
3. `--no-wait`: print the 202 body and exit 0.
4. Otherwise, wait for the turn to finish, signalled by an assistant `interactive.message` or `interactive.ended`. Ignore `interactive.token`. Then `GET /instances/{id}/interact/history` and print the **completed reply** taken from that history response, so the printed content comes from REST. Exit 0.
5. An `interactive.error` event → exit 6 (the server failed the accepted turn). The run ending failed or cancelled while waiting → exit 7. `--timeout` → exit 8. In every case the turn keeps running or ends on the server; `arb` never cancels it.
6. The same reconnection policy as §3.4 applies while waiting. After reconnecting, `arb` checks history to detect a reply that arrived during the gap.

### 3.6 `arb workflow check-refs` (CLI-only, read-only)

- **Reads through REST only:**
  - every workflow from `GET /workflows`, paging internally until the list is exhausted **(my call)**, because the no-automatic-paging rule governs listing commands, not this composite check;
  - each workflow's file list and file contents;
  - the `@lib` listing and every private and shared `@lib` file, through phase 2's routes.
- **Rules** come from data embedded in `adapter/apiparity`:
  - **removed tools:** the four parity rows marked "removed in phase 5", matched in bare and harness-prefixed forms (for example with an `mcp__arbitron__` prefix);
  - **obsolete fields:** the key-difference file. A tool's obsolete key is reported only when the same file also names that tool, which limits false positives on short keys such as `ID` **(my call)**.
- **Output:** one NDJSON finding per line. Each finding identifies the workflow name or `@lib` scope, the file, the line, the kind (`removed_tool` or `obsolete_field`), the tool, and the matched text.
- **Exit:** 0 when clean, **5** when there are findings (my call; a validation-style outcome, distinct from the error codes 3, 4 and 6). Other errors follow the phase-3 contract.
- It performs no writes. Repairs go through the normal workflow update path (phase 5).
- **Version handshake:** normal, with no exemption. Both the "before" and the "after" runs target servers at the phase-4 build or later, which have `apiVersion` and the `@lib` routes.
- **Server selection:** the standard phase-3 rules (`--server` or `ARB_SERVER`). The operator supplies each server at run time. No server list is ever committed.

### 3.7 Signals (my call)

Ctrl-C ends `system watch` with exit 0, its normal end. It ends `instance watch` and the waiting `interactive send` with exit 130, the shell convention; the run or turn continues on the server.

### 3.8 Distribution

- `make dist` also builds `arb_<version>_<os>_<arch>` for the same platforms as `arbitron`, with the same ldflags (build-info targets from phase 1). `SHA256SUMS` covers both binaries, and the existing signing in `make release` covers it unchanged.
- `.github/workflows/release.yml` publishes the `arb` artifacts with the existing ones. The pipeline structure and release body are unchanged.
- `install.sh` installs `arb` into the same bin directory as `arbitron`, for both shared and per-user layouts, and upgrades it the same way.

### 3.9 Scripts

`scripts/arb/install-lib.sh` writes `@lib` through `arb` and phase 2's REST file routes instead of posting to `/mcp`. It keeps its existing safety properties (no curlrc, no redirects, bounded time, refuses on failure) and its exit behaviour. Any other script in this repo that posts to `/mcp` moves the same way.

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
  3. create and validate a workflow with an interactive node;
  4. write and read a workflow file and an `@lib` file;
  5. trigger the workflow with `--quiet`;
  6. `interactive send` an answer and receive the reply;
  7. `instance watch` to completion (exit 0);
  8. read the trace and variables;
  9. pause, resume, retry and rerun;
  10. manage a schedule;
  11. run `workflow check-refs`.

## 4. Data flow

```
instance watch:
  open WS /instances/{id}/ws[?subtree=1] → GET /instances/{id}
    terminal? → arb.state line → exit 0|7
    else stream events → own end event → exit 0|7 ; --timeout → 8
    drop → 3× reconnect (1s,2s,4s) + re-GET → else exit 6

interactive send:
  open WS /instances/{id}/ws → POST /interact/messages
    refused → exit 3|4|5
    202 + --no-wait → print 202 body → exit 0
    202 → wait: interactive.message(assistant)|interactive.ended → GET /interact/history → print reply → 0
                interactive.error → 6 ; run failed/cancelled → 7 ; --timeout → 8

check-refs:
  GET /workflows (paged) → per workflow: files list + reads
  @lib list → private + shared reads
  scan with embedded rules (removed tools + key-difference file) → NDJSON findings → exit 0|5
```

## 5. Data Provenance

| Input | Producer that feeds it in production |
|---|---|
| Instance event stream | `adapter/http/stream_handler.go` `HandleWebSocket` (`:116`), subtree mode `:141` |
| System event stream | `adapter/http/system_stream_handler.go` |
| Event envelope and end-of-run types | `domain/engine/ports.go:287-303` |
| Instance state snapshot | `GET /api/v1/instances/{id}` → `apimap`/`apidto` instance type (phase 1) |
| Reply-finished signal | `domain/engine/conversation.go` (`interactive.message` role assistant, `interactive.ended`) published on `ds.bus` |
| Failed-turn signal | Phase-2 accept-then-run publishing `interactive.error` on `ds.bus` |
| Reply content | `GET /instances/{id}/interact/history` (phase 2) |
| Send acceptance | `POST /instances/{id}/interact/messages` → 202 (phase 2) |
| Check: workflow list, files | Existing `GET /workflows`, `GET /workflows/{name}/files`, `GET /workflows/{name}/files/*` (`adapter/http/server.go:294-309`) |
| Check: `@lib` content | Phase-2 `@lib` support on the file routes |
| Check: removed tool names | `adapter/apiparity` rows marked "removed in phase 5" (phase 2) |
| Check: obsolete keys | `adapter/apiparity` key-difference file (phase 2), kept honest by the phase-2 guard |
| Server to check | Operator-supplied per run via `--server` / `ARB_SERVER` (by design, never committed) |
| Release artifacts | `Makefile` `dist`/`release`, `.github/workflows/release.yml` |
| Install location | `install.sh` bin-directory helper |
| Root-test provider | `httptest` fake upstream behind a connection created through `arb` (pattern: `model_pins_interactive_http_midstream_wiring_test.go`) |

There are no unresolved dependencies.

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
- **Extends:** `adapter/restclient` (websockets), `adapter/arbcli` (composite and CLI-only commands), `Makefile`, `release.yml`, `install.sh`, `install-lib.sh`, docs.
- **No server code changes.**

## 7. Error handling

- A watched run that fails or is cancelled → 7. A timeout → 8. An unrecoverable connection drop → 6, after three reconnect attempts. An unknown or invisible instance → 3, from the websocket's pre-upgrade 404 or the GET.
- An interactive refusal → 3, 4 or 5. A failure after acceptance (`interactive.error`) → 6. The run ending while waiting → 7. A timeout → 8. The turn is never cancelled by `arb`.
- `check-refs` findings → 5. Read errors follow the phase-3 contract. A file that can't be read is reported as an error, not silently skipped.
- Interrupts → 0 for `system watch`, 130 for the others.

## 8. Testing — STRICT TDD (all five categories required)

- **Happy path:** `instance watch` on a run that completes prints events and exits 0. `interactive send` prints the assistant reply and exits 0. `check-refs` on a clean server prints nothing and exits 0. `make dist` produces `arb` and `arbitron` artifacts, with both in `SHA256SUMS`. `install.sh` installs both (bats).
- **Success:** `--subtree` includes child events and ends only on the parent's end event. `--no-wait` returns right after the 202. `system watch` streams visible events. `install-lib.sh` writes `@lib` through REST. The root test passes, with the real `arb` binary in a clean environment.
- **Failure:** a failed run → 7, and a cancelled run → 7. Seeded workflows and `@lib` files that name a subscribe tool or an obsolete key of a named tool produce findings and exit 5. An overlapping send → 5. An unknown instance → 3.
- **Error:** a dropped websocket produces three `arb.reconnecting` lines with increasing delays, then exit 6 naming the URL. An `interactive.error` after acceptance → 6. A server that is down at start → 6. An unreadable file during the check is reported, not skipped.
- **Edge case:**
  - an already-finished run prints one `arb.state` line and exits immediately with 0 or 7;
  - `--timeout` → 8;
  - a reply that arrives immediately after the 202 is still caught (proves the websocket is opened before posting);
  - `interactive.ended` arrives instead of a message;
  - a run that finishes during a reconnect gap is detected by the re-fetch;
  - Ctrl-C exit codes;
  - both `@lib` scopes are scanned;
  - a key that matches but whose tool is not named in the file is **not** reported;
  - workflow-list paging runs until the list is exhausted;
  - interactive token events are ignored.
