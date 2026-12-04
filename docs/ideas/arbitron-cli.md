# `arb`: a command-line client for Arbitron

**Status:** idea, ready to build. To be built with `feature-pipeline` (`idea_path` = this file).
**Written:** 2026-12-03
**Parent idea:** [The Arbitron Method](arbitron-method.md) §4.4. This doc replaces §4.4 as the source of truth for the CLI.

**Scope:** three parts, delivered in order:

- **A. One set of response shapes.** MCP tools return the same response types (DTOs) as the matching REST routes. The non-functional MCP subscribe tools are removed.
- **B. A REST API at parity with MCP.** Every MCP tool has a REST route.
- **C. The `arb` CLI.** A separate Go binary that can do everything the MCP server does, over REST only. A three-way parity test (MCP tool ↔ REST route ↔ `arb` command) keeps them in step.

The work also repairs everything that consumes the changed shapes: bundled samples, workflows already loaded on a running server, scripts, and docs (§8).

**Explicitly out of scope (for now):**
- Authentication. Version 1 targets **local mode only** (§10 records the direction for org and edge mode).
- A TUI, shell completion beyond what Cobra generates for free, and Windows builds.
- Turning the dashboard's REST-only reads (dashboard stats, graph state, layout views) into CLI commands. They may be added later; they are not part of parity.

---

## 1. Why this exists

- **Context cost.** The MCP server's tool schemas are loaded into every agent session that connects, whether the session uses them or not. A CLI costs nothing until a command runs.
- **Any harness, any script.** A CLI works the same from Claude Code, Codex, pi and opencode, and from `@lib` scripts, gates and CI jobs. Today a script that needs a capability REST lacks has to speak MCP over HTTP (`scripts/arb/install-lib.sh` does exactly this for `@lib`).
- **One public API.** REST becomes the complete, documented API. MCP and the CLI are both clients of the same service layer, with the same shapes.

**Success looks like:** an agent with no Arbitron MCP server configured can author, validate, trigger, watch, answer, and administer workflows using only `arb`, and the output it reads is the same JSON it would have got from REST.

## 2. What exists today (grounding)

- **MCP server:** 86 tools (`adapter/mcp/tools_*.go`). Almost all are thin wrappers: one call into the same domain services REST uses, behind the same auth middleware. None calls an LLM, and none chains workflow-level steps.
- **REST:** routes under `/api/v1` (`adapter/http/server.go`). About 27 MCP tools have no REST route (table in §6). REST also has things MCP lacks: websockets (`/ws`, `/instances/{id}/ws`), dismissals, graph state, layout reads and dashboard stats.
- **Shapes differ.** Several MCP tools marshal raw domain structs: PascalCase keys, no derived fields. Examples are `instance_get`, the trace and variables tools, and the `EnrichedInstanceSummary` fields in `instance_list`. The REST handlers return curated DTOs with camelCase keys. Settings keys also differ: MCP uses `catalog_url`, REST uses `catalogUrl`.
- **The subscribe tools do nothing.** `instance_subscribe`, `instance_unsubscribe`, `system_subscribe` and `system_unsubscribe` register with a subscription manager whose event callback is never set in production. Events are dropped, and one manager is shared by every MCP session.
- **`interactive_send_message`** returns `{"status":"sent"}`, not the reply. A caller must poll `interactive_get_history`. REST does interactive turns over the instance websocket.
- **Local mode needs no credentials.** Every request is the local admin (`adapter/http/auth_middleware.go`). Org mode already has bearer tokens (`token_*`) and an RFC 8628 device grant (`/auth/device/code`, `/auth/device/token`, dashboard approval at `/auth/device`).
- **Already fixed** (before this work starts): `workflow_stats` now goes through the workflow service's visibility check; `instance_list` hides submitter account identities from non-owners; `instance_get` no longer returns the webhook secret hash; queue-cap and Teams-webhook updates are admin-only on both surfaces.

## 3. Product outcomes (acceptance)

Each outcome is testable. The build is done when all of them hold.

1. **Parity.** Every MCP tool has a REST route and an `arb` command, or is on the exemption list (§7) with a reason. The parity test fails on any gap, in any direction.
2. **Same shapes.** For every tool and route pair, MCP and REST return the same JSON for the same request: same keys, same casing, same derived fields, same redactions. A test asserts this per pair.
3. **CLI round trip.** From a clean shell with only `arb` on `PATH` and a local-mode server running, an agent can do all of these without MCP:
   - create a workflow;
   - validate it;
   - read and write its files and `@lib` files;
   - trigger it;
   - watch it to completion;
   - answer an interactive node;
   - read its trace and variables;
   - pause, resume, retry and rerun it;
   - manage profiles, connections and schedules.
4. **Scriptable.** Output is JSON by default. Exit codes are stable and documented (§5.5). Errors go to stderr as JSON. A gate script can branch on the exit code alone.
5. **Discoverable by agents.** `arb --help` and `arb <noun> --help` are enough to use the CLI correctly. `arb commands --json` prints the whole command tree with flags and descriptions, so an agent can learn it in one call.
6. **Watch works.** `arb instance watch <id>` streams events until the instance ends and exits with a code derived from the final state. `arb system watch` streams server-wide events visible to the caller.
7. **Interactive works.** `arb interactive send <id> "message"` prints the assistant's reply when the turn completes (it waits by default).
8. **Nothing broke.** Every bundled sample validates and its tests pass. Every workflow loaded on the operator's servers still validates. `scripts/arb/install-lib.sh` writes `@lib` through REST. Docs no longer describe the old MCP shapes or the subscribe tools.
9. **Ships with the server.** `make dist` builds `arb` for the same platforms as `arbitron`. The release tarball and `install.sh` install both.

## 4. Decisions locked (owner, 2026-12-03)

| Decision | Outcome |
|---|---|
| Transport | **REST only.** The CLI never speaks MCP and never touches the database. Authorization stays in the service layer. |
| Parity | REST gains a route for every MCP tool, so the CLI is a 1:1 experience. |
| Shapes | MCP returns the REST DTOs. One definition per response type, used by both. |
| Subscribe tools | **Removed** from MCP. The CLI's `watch` commands use the existing websockets. |
| Interactive | REST gets HTTP routes for send and history. `arb interactive send` waits for and prints the reply. |
| Binary name | **`arb`**, a separate binary from the `arbitron` server. |
| Auth | **Local mode only** in version 1. Org and edge mode come later (§10). |
| Consumers | Repairing bundled samples, loaded workflows, scripts and docs is part of this work, not a follow-up. |
| Build | `feature-pipeline`, from this idea doc. |

## 5. The CLI

### 5.1 Command shape

`arb <noun> <verb> [args] [flags]`, mapped one-to-one from MCP tool names:

- `workflow_list` → `arb workflow list`
- `instance_trigger` → `arb instance trigger <workflow>`
- `workflow_group_upsert` → `arb workflow group upsert <workflow>`
- `model_identity_policy_get` → `arb model-identity-policy get`

The rules:
- Nouns use kebab-case.
- The identifying argument (a workflow name, instance id, profile alias, connection name, schedule id or token id) is **positional**. Everything else is a flag.
- Flag names are the MCP argument names in kebab-case: `newName` → `--new-name`, `base_url` → `--base-url`.

New commands beyond MCP: `arb instance watch`, `arb system watch`, `arb commands`, `arb version`. Optional REST-only conveniences such as `arb instance dismiss` may be added but are not part of parity.

### 5.2 Input conventions

- **Documents** (a workflow manifest, a group definition, a policy's rules): `--file <path>`, or `--file -` for stdin.
- **File content** (`workflow files write`): `--file <path>` or stdin. Never a flag value.
- **Trigger inputs:** `--input key=value` (repeatable; the value is a string) and `--inputs-json '<json>'` or `--inputs-json @file.json` (typed values). When both are given, `--input` wins key by key.
- **Secrets** (`connection create/update --api-key`): never as a flag value, because flags land in shell history and process listings. Use `--api-key-file <path>`, `--api-key-file -` for stdin, or the `ARB_API_KEY` environment variable. The CLI never echoes a key.
- **Times:** RFC 3339.

### 5.3 Server selection

Precedence, highest first:
1. `--server <url>`
2. `ARB_SERVER`
3. `server:` in `~/.config/arb/config.yaml` (or `$XDG_CONFIG_HOME/arb/config.yaml`)
4. `http://localhost:8080`

HTTPS uses the system trust store. `--ca-cert <path>` and `ARB_CA_CERT` add a CA for a self-signed local server. There is no `--insecure` flag.

### 5.4 Output

- **Default: JSON on stdout,** exactly the REST response body. Pretty-printed when stdout is a terminal, compact otherwise.
- `--table` renders a human table for list and get commands. Its columns are an implementation choice and not a contract.
- `--quiet` prints only the identifier for create and trigger commands (the instance id, workflow name and so on), for scripts.
- **Errors:** a JSON object on stderr, `{"error":{"code":"NOT_FOUND","message":"...","status":404}}`, reusing the REST error code.
- **`watch` commands:** newline-delimited JSON events on stdout, one per line.

### 5.5 Exit codes

| Code | Meaning |
|---|---|
| 0 | Success. For `instance watch`: the instance completed. |
| 1 | Unexpected error (a bug, an unparseable response) |
| 2 | Usage error: bad flags or arguments (no request was sent) |
| 3 | Not found (404) |
| 4 | Refused: unauthenticated or forbidden (401, 403) |
| 5 | Rejected input: validation or conflict (400, 409, 422) |
| 6 | Server unreachable, or a 5xx response |
| 7 | `instance watch`: the instance ended failed or cancelled |
| 8 | Timed out (`--timeout` on `watch` or `interactive send`) |

### 5.6 Long-running commands

- **`arb instance watch <id>`** connects to `/instances/{id}/ws`, prints events until the instance reaches a terminal state, and exits 0 or 7. `--subtree` includes spawned children. `--timeout <duration>` exits 8. If the instance is already terminal, it prints the final state and exits immediately.
- **`arb system watch`** connects to `/ws` and streams until interrupted.
- **`arb interactive send <id> <message>`** posts the message, then waits for the turn to finish and prints the reply. `--no-wait` returns as soon as the server accepts the message. `--timeout` applies.
- **`arb interactive history <id>`** prints the conversation.
- A dropped websocket reconnects with backoff, three times, then exits 6.

### 5.7 Version handshake

`arb version` prints the CLI's version and the server's. The server reports its version on `GET /api/v1/health` (added in part B) along with an **API version integer**. The CLI refuses to run (exit 1, with a message naming both versions) when the server's API version is older than the oldest the CLI supports. A newer server is fine.

### 5.8 Technology

- Go, in this module. The entry point is `cmd/arb`, a Cobra composition root like `cmd/arbitron`.
- The REST client lives under `adapter/` (for example `adapter/restclient`). It uses only `net/http` and a websocket client already in `go.mod`.
- **The CLI imports the shared DTO package** (§6.1) to decode responses, so a shape change breaks the CLI's build, not its users.
- The CLI never imports domain services, SQLite or the MCP packages.
- `make dist` builds `arb_<version>_<os>_<arch>` next to `arbitron_*`, included in `SHA256SUMS` and the signed release. `install.sh` installs `arb` beside `arbitron`.

## 6. The server work

### 6.1 Part A: one set of shapes

- **What moves:** the REST response DTOs and their mapping functions (`toInstanceResponse` and the like) move into one package that both `adapter/http` and `adapter/mcp` import, for example `adapter/apidto`.
- **What MCP does:** every MCP tool returns the DTO of its matching REST route.
- **Keys:** camelCase everywhere, as REST has today. Settings keys follow REST (`catalogUrl`, `teamsWebhookUrl`).
- **Redactions live in the mapping,** so neither surface can skip them. Examples: the submitter identity rule, never returning a secret hash, and redacted webhook URLs.
- **The subscribe tools are deleted,** along with the subscription manager, which has no other users.

**This is a breaking change to MCP output.** It ships in one release with a changelog entry. §8 lists what to repair.

### 6.2 Part B: REST parity

New routes, proposed paths (the builder may adjust a path, but not drop a capability):

| MCP tool | REST route |
|---|---|
| `connection_list` / `_get` / `_create` / `_update` / `_delete` | `GET /connections`, `GET /connections/{name}`, `POST /connections`, `PUT /connections/{name}`, `DELETE /connections/{name}` |
| `connection_models` | `GET /connections/{name}/models` |
| `profile_list` / `_get` / `_create` / `_update` / `_delete` | `GET /profiles`, `GET /profiles/{alias}`, `POST /profiles`, `PUT /profiles/{alias}`, `DELETE /profiles/{alias}` |
| `provider_capabilities` | `GET /providers/capabilities` |
| `model_catalog_list` / `_refresh` | `GET /model-catalog`, `POST /model-catalog/refresh` |
| `model_identity_policy_get` / `_update` | `GET /model-identity-policy`, `PUT /model-identity-policy` |
| `workflow_rename` | `POST /workflows/{name}/rename` |
| `workflow_duplicate` | `POST /workflows/{name}/duplicate` |
| `workflow_unpublish` | `POST /workflows/{name}/unpublish` |
| `workflow_archive` / `_unarchive` | `POST /workflows/{name}/archive`, `POST /workflows/{name}/unarchive` |
| `workflow_transfer_ownership` | `POST /workflows/{name}/transfer` |
| `workflow_audit` | `GET /workflows/{name}/audit` |
| `workflow_group_get` / `_upsert` / `_delete` | `GET`, `PUT` and `DELETE` on `/workflows/{name}/groups/{nodeId}` |
| `workflow_*_file` with `name: "@lib"` | The existing file routes accept `@lib` as the name, plus `?scope=private\|shared`, with the same rules as MCP: an effective read, private by default for writes and deletes, and admin plus audit for shared writes |
| `interactive_send_message` | `POST /instances/{id}/interact/messages` (202) |
| `interactive_get_history` | `GET /instances/{id}/interact/history` |
| (version handshake) | `GET /health` adds `version` and `apiVersion` |

Each new route calls the same service method as its MCP tool and enforces the same authorization in the service, not in the handler. A tool whose handler holds logic a REST route would need too moves that logic into the service. Examples: `workflow_audit`'s admin check, and `interactive_get_history` reading the repository directly.

The schedule enable and disable routes stay. MCP expresses them through `schedule_update`, so they need no new tools.

### 6.3 The parity test

A Go test that builds the real router and MCP server the way `cmd/arbitron` does, and enumerates:
- the MCP tool list;
- the REST route table, from chi's route walker;
- the `arb` Cobra command tree.

It checks a single mapping table, `parity.go`, with one row per tool: tool name, REST method and path, `arb` command path, or an exemption with a reason. It fails when:
- a tool, route or command is missing from the table;
- a row points at something that doesn't exist;
- an exemption has no reason.

Exemptions start as: REST-only reads (dashboard stats, graph state, layout views, dismissals, `/me`, webhooks, auth routes) and the websockets, with `arb instance watch` and `arb system watch` mapped to the websockets instead of to tools.

A second test, run per row, asserts MCP and REST return identical JSON for the same fixture (outcome 2).

## 7. Exemption rules

- A REST route may exist with no MCP tool and no `arb` command only when it serves the browser: dashboard views, the auth flow, or webhooks.
- No MCP tool may exist without a REST route. There is no exemption for that direction.
- The CLI may add commands that compose REST calls (`watch`, `interactive send` waiting for the reply), but every MCP capability is reachable by a command that maps to exactly one route.

## 8. Repairs (part of this work)

The MCP shape change and the removed tools break readers of the old shapes. Each delivery phase re-checks these:

1. **Bundled samples** (`samples/**`). No sample reads MCP output today; confirm with a search for the old PascalCase keys and the removed tool names, and run every sample's tests. Any agent template that tells an agent to call an MCP tool is rewritten to use `arb`.
2. **Loaded workflows on a running server.** These live outside the repo. Ship a read-only check, `arb workflow lint-refs` or a script under `scripts/ops/`, that lists every loaded workflow and `@lib` file that names a removed tool or reads an old key. Run it against each server before and after the release. Fixes to loaded workflows go through the normal workflow update path, never by editing files by hand.
3. **Scripts.** `scripts/arb/install-lib.sh` writes `@lib` through the REST file routes (then through `arb`) instead of MCP over HTTP. Any other script that speaks `/mcp` moves to REST.
4. **Docs.** Update the README (the CLI, the changed MCP shapes, the removed subscribe tools), `AGENTS.md` (the MCP section, `@lib` access), the method doc §4.4 (points here), and any design or spec that lists the subscribe tools as working.
5. **Agent operating instructions.** Any skill, goal statement or orchestrator instruction in this repo that tells an agent to use the Arbitron MCP tools gets an `arb` equivalent. MCP stays supported; the CLI becomes the documented default for agents and scripts.

## 9. Testing

- **Strict TDD,** with the project's five scenario categories (happy path, edge cases, error handling, boundaries, integration) for every new route, command and mapping.
- **Each REST route:** handler tests with an admin, a regular user who may act, and a regular user who may not. Authorization is asserted at the service.
- **Each `arb` command:** an end-to-end test against an `httptest` server running the real router (not mocks). It asserts the request sent, the stdout JSON, the stderr error shape and the exit code.
- **The parity and shape tests** (§6.3).
- **One root test** that starts a real local-mode server, triggers a stub-provider workflow with `arb`, watches it to completion, answers an interactive node, and reads the trace. This proves the CLI is wired and fed, not just compiled.
- **The dashboard is unaffected:** its REST calls keep working. Run its gate (`npx tsc --noEmit`, `npx vitest run`) after part A in case any shared DTO field changed.

## 10. Later: authentication

Version 1 sends no credentials, and works against local mode only. Against a server in org or edge mode it gets 401 and exits 4 with a message saying `arb` supports local mode only so far.

The direction for later, recorded so version 1 doesn't block it:
- **Org mode:** `arb login` uses the existing device grant. It prints the verification URL and a user code; the owner approves in the dashboard; the token is stored in the OS keychain, falling back to a mode-0600 file. `ARB_TOKEN` overrides. `arb logout` revokes the token.
- **Entra and other OIDC deployments:** the same device grant behind the deployment's identity provider. This is designed when deployed mode is built.
- **Edge mode** (an edge proxy verifies identity): needs its own design, because loopback tokens don't apply there.
- **In version 1:** the client sends an `Authorization` header if `ARB_TOKEN` is set. This costs nothing now and lets org mode work with a hand-minted token before `arb login` exists.

## 11. Defaults if asked

For questions this doc doesn't settle explicitly, these are the answers.

| Question | Answer |
|---|---|
| Separate module or repo for the CLI? | No. Same module, `cmd/arb`. |
| CLI framework? | Cobra, as `cmd/arbitron` uses. |
| Pagination flags? | `--limit` and `--offset`, passed to REST as-is. No auto-paging. |
| Colour in `--table`? | None. |
| Should `arb` start a server if none is running? | No. Exit 6 and say which URL it tried. |
| Config file format? | YAML, with only `server` and `ca_cert` for now. |
| Does `arb` cache anything? | No. |
| Does `--table` need tests? | Only that it renders without error for each list and get command; columns are not a contract. |
| Should MCP tool descriptions change? | Only where the shape or behaviour changed. |
| Can a route's path differ from §6.2? | Yes, if the parity table records it. A capability cannot be dropped. |
| What if a tool's logic doesn't fit one service call? | Move the logic into the service so MCP and REST both call one method. |
| Telemetry or update checks in the CLI? | None. |
| Windows? | Not a target. |

## 12. Escalate, don't guess

Stop and ask the owner when:
- a parity row would need a new domain capability rather than a route over an existing service method;
- an authorization rule differs between the MCP tool and the REST route and it isn't obvious which is right;
- a loaded workflow can't be repaired without changing its behaviour;
- the shape change would break a dashboard view in a way that needs a UI decision.

## 13. Build order

1. **Part A:** the shared DTO package; MCP returns DTOs; delete the subscribe tools; add the shape test. Repairs for samples, scripts and docs for the shape change.
2. **Part B:** the REST parity routes, the version handshake, and the parity test (MCP ↔ REST, with the `arb` column checked once the CLI exists).
3. **Part C:** `cmd/arb` and the REST client: the noun commands, `watch`, interactive, the output and exit-code contract, `arb commands --json`, `make dist` and `install.sh`, and the root test. The parity test gains its `arb` column.
4. **Rollout:** run the loaded-workflow check against each server, release, and update the agent instructions (§8.5).

Each phase is a mergeable PR on its own.
