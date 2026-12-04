# `arb` CLI — Design Phase 3: `arb` core

**Spec:** `docs/specs/2026-12-04-arb-cli-spec.md`
**Idea doc (context only):** `docs/ideas/arbitron-cli.md`
**Depends on:** Phase 1 (`apidto`, `buildinfo`), Phase 2 (REST parity routes, `/health` handshake, `apiparity` table).
**Cross-phase decisions and package map:** see phase 1, §0.

## 1. Purpose and scope

Ship the `arb` binary with every request/response command, the full scripting contract (input, output, errors, exit codes), server selection, the version handshake, help, and machine-readable discovery. The parity test gains its `arb` column.

In scope:

- `cmd/arb` (composition root), `adapter/restclient` (HTTP part), `adapter/arbcli`.
- The declarative command table and generic runner, covering every non-composite parity row.
- `arb version`, `arb commands --json`, `--help` everywhere.
- `arb interactive history` (a plain GET).
- Input conventions: documents, file content, secrets, trigger inputs, times.
- Output: canonical JSON value, terminal re-indent, compact redirected JSON, `--table`, `--quiet`.
- Error envelope on stderr and the exit-code contract (codes 0–6; 7 and 8 arrive in phase 4).
- Server selection, the extra CA certificate, the optional environment token.

Out of scope for this phase:

- `instance watch`, `system watch`, the waiting `interactive send`, and `workflow check-refs`. These are phase 4.
- `make dist` and `install.sh`. That is phase 4.
- Docs. That is phase 4.

## 2. Existing architecture this phase extends

- `cmd/arbitron` is a Cobra composition root. Cobra (`github.com/spf13/cobra`) and `nhooyr.io/websocket` are already in `go.mod`. A YAML parser is available (`gopkg.in/yaml.v3`, currently indirect; `knadh/koanf/parsers/yaml` direct).
- REST errors use `adapter/http/errors.go:ErrorResponse`: `{"error":"message text","code":"CODE"}`. The CLI decodes this existing flat envelope and wraps it in its own nested scripting envelope; it must not expect a nested REST `error` object.
- The server's default listen port is 8080 (`adapter/config/loader.go:26`).
- Phase 2 provides `adapter/apiparity` (one row per tool with method and path, or an exemption), `/health` with `apiVersion`, and the REST parity routes.
- MCP tool argument definitions (names, required flags, descriptions) are the `gomcp.NewTool(...)` declarations in `adapter/mcp/tools_*.go`.

## 3. Components

### 3.1 `cmd/arb` — composition root

It builds the root command from `adapter/arbcli`, injecting the build-info version, the process environment, stdin, stdout and stderr, and actual terminal detection (`github.com/mattn/go-isatty`, already pinned, so `/dev/null` stays redirected output). It contains no command logic. It exits with the code `arbcli` returns.

### 3.2 `adapter/restclient` — REST client (HTTP)

- It resolves the base URL and appends `/api/v1`.
- TLS uses the system trust store plus an optional extra CA certificate. **There is no option to skip verification.**
- If `ARB_TOKEN` is set in the environment, it sends it as a bearer `Authorization` header. It never reads a token from a flag and never stores one.
- It returns the raw response body, status, and decoded flat REST error envelope for non-2xx responses. Canonical parity operations return JSON; legacy raw-file/204 browser routes are not command targets. Status is authoritative even if a proxy supplies a malformed error body.
- Transport failures are reported as "unreachable", carrying the URL it tried.
- It offers a typed health call, decoding `apidto`'s health type.
- It never retries HTTP mutations and never caches. Websocket reconnection belongs to phase 4. A bounded client context/transport may be injected for operational scripts without adding a new convenience command.

### 3.3 `adapter/arbcli` — command table

One entry per command. Each entry declares:

- the noun path and verb (nouns in kebab-case, mapped one-to-one from MCP tool names, e.g. `workflow_group_upsert` → `arb workflow group upsert`);
- the **parity row** it implements, by MCP tool name, or a **marker**: `composite` (hand-written, still tied to a parity row) or `cli-only` (no parity row: `version`, `commands`; in phase 4 also `instance watch`, `system watch` and `workflow check-refs`);
- its arguments: logical MCP argument name/type/requiredness/description, CLI input source (positional identifier, named flag, file, stdin or environment), and independent REST destination (escaped path parameter, query parameter, or JSON body field). An identifier may be both positional and a path parameter; these are not alternative locations. Token tools have no command (owner decision DEP-TOKEN-POLICY: permanent spec-non-goal CLI exclusion);
- for create and trigger commands, the response field that `--quiet` prints.

HTTP method/path bindings are **not** duplicated in the entry. They come from the parity row, including the acceptance/result-read bindings used by interactive send.

**Flags are derived from the table.** Default names are kebab-case (`newName` → `--new-name`, `base_url` → `--base-url`), with explicit safe-input overrides: identifiers are positional, secrets have source flags only, documents use `--file`, and variables use the typed input conventions. No automatic schema conversion may create a secret value flag.

### 3.4 `adapter/arbcli` — generic runner

It turns table entries into Cobra commands and runs them all the same way:

1. Parse and validate arguments locally. Any usage error exits 2 **before any request is sent**.
2. Choose the server (§3.7) and run the version handshake (§3.8).
3. Build the request from the parity row's method and path, with positional and path parameters substituted (URL-escaped), query parameters, and the JSON body.
4. Send it through `restclient`.
5. On 2xx, write the output (§3.6) and exit 0. On non-2xx, write the error (§3.9) and exit with the mapped code.

Composite and CLI-only commands are hand-written. They are registered in the same table, so help, discovery and the parity test see them.

### 3.5 Input conventions

- **Documents** (a workflow manifest, a group definition, policy rules): `--file <path>`, or `--file -` for stdin.
- **File content** (`workflow files write`): `--file <path>` or stdin. It is never a flag value.
- **Trigger inputs:** `--input key=value` (repeatable; string values) and `--inputs-json '<json>'` or `--inputs-json @file.json` (typed values). Both may be given; `--input` wins key by key. The result fills REST's typed variables object; MCP's JSON-encoded `variables` string is a transport encoding, not the CLI type. `--inputs-json -` reads typed JSON from stdin. Reject attempts by two arguments to consume the same stdin stream.
- **Secrets:** connection `api_key`, Teams webhook URLs, credential-bearing connection extras and catalog URLs must use environment variables, files or stdin; never a flag containing the secret. Connection `base_url` remains one logical string argument using `SourceURL`: use credential-free `--base-url`, or mutually exclusive `--base-url-file <path|->` for userinfo, query data or fragments (including a non-secret query URL). Direct sensitive URLs fail locally without echo; the file source participates in stdin conflict detection and diagnostic secret registration. For `api_key`, use `--api-key-file <path>`, `--api-key-file -`, or `ARB_API_KEY`; an explicit file wins over the environment. Preserve omitted-versus-clear update semantics. Secret-bearing document fields are read through `--file`. Errors, usage, debug output and URL diagnostics must redact supplied secret material; reject credentials embedded in `--server` URLs so reporting the selected server cannot echo them. Resolved DEP-TOKEN-POLICY excludes every token command permanently; resolved DEP-SECRET-OUTPUT places URL/metadata redaction in the shared server mappers before CLI consumption.
- **Times:** RFC 3339, validated locally. An invalid time is a usage error (exit 2).
- **Listing:** locally validate non-negative offsets and valid explicit limits, then forward one window to the phase-2 pagination contract (DEP-PAGING). There is no automatic paging, and flags that a server ignores do not count as supported.

### 3.6 Output

- **Default:** preserve the canonical REST JSON value, including numeric lexemes. Validate before writing; use JSON indentation on a terminal and JSON compaction when redirected, with a final newline. Neither operation decodes and re-encodes values. This meets the spec's compact redirected-output requirement even though existing REST encoders append whitespace.
- **`--table`:** list and get commands decode the body as generic JSON and render a plain, uncoloured table. The columns are an implementation choice and **not a contract**.
- **`--quiet`:** create and trigger commands print only the identifier at the field path declared by the table. Resolve the dotted object-key path in task 2’s `writeQuiet` from raw canonical JSON (including `profile.alias`), reject missing/non-scalar identifiers as INTERNAL/exit 1, and preserve numeric lexemes. Creation/trigger aliases publish, copy, duplicate, rerun and schedule run-now also declare quiet IDs. Only run-now declares `QuietAbsentWhenFalse: "fired"`: explicit `fired:false` means no run was created, so quiet output is zero bytes/exit 0; a missing/wrong-type predicate or a fired result without its ID is INTERNAL/1. `Command` supplies this policy through `RunContext` to `Emit`; ordinary JSON is unchanged. Task 2's `TestWriteQuiet` and task 4's missing-field test pin this contract.

### 3.7 Server selection and TLS

Precedence, highest first:

1. `--server <url>`
2. `ARB_SERVER`
3. `server` in `$XDG_CONFIG_HOME/arb/config.yaml`, or `~/.config/arb/config.yaml` when `XDG_CONFIG_HOME` is unset
4. `http://localhost:8080`

The extra CA certificate follows the same order: `--ca-cert`, then `ARB_CA_CERT`, then `ca_cert` in the config file. The config file holds only `server` and `ca_cert`. `arb` never writes it.

`arb` does not start a missing server, cache responses, collect telemetry or check for updates.

### 3.8 Version handshake and `arb version`

- Before its first API request, every network command calls `GET /health` once and compares `apiVersion` with the oldest version `arb` supports (1). A **missing** `apiVersion` (a server from before phase 2) or an older one → exit 1, with a message naming both versions (the server's shown as "unknown" when absent). A **newer** server is accepted.
- `arb version` emits JSON with CLI build metadata and the server's version/API version (server unknown if unavailable). It exits 0 when supported, 1 when incompatible, and 6 when unreachable; other HTTP failures retain the standard status-derived exit codes. In every case stdout contains the CLI version, with any error in the standard JSON stderr envelope.
- `arb commands` and `--help` send no request.

### 3.9 Errors and exit codes

On error, stderr gets one JSON object: `error` with `code`, `message` and `status`. The code is the REST error code when the server sent one. Errors that `arb` itself detects use its own codes **(my call)**: `USAGE`, `UNREACHABLE` (the message names the URL it tried), `INCOMPATIBLE_SERVER`, `INTERNAL`.

| Exit | When |
|---|---|
| 0 | 2xx |
| 1 | Unexpected error, unparseable success response, or unsupported server version |
| 2 | Invalid usage (no request sent) |
| 3 | 404 |
| 4 | 401, 403; retain the safe server message and explain that only local mode is a supported deployment target when useful |
| 5 | 400, 409, 422, and any other 4xx **(my call)** |
| 6 | Connection failure, or any 5xx (including 501 and 503) |

Exit codes 7 and 8 are added in phase 4.

### 3.10 `arb commands --json`

It prints the whole command tree, read from the command table: for each command, its path, description, positional arguments, flags including inherited server/CA/output controls (name, type, required, description), input kinds, and marker (`composite` or `cli-only`, when present). This is enough for an agent to learn the CLI in one call.

### 3.11 Parity test: `arb` column

The phase-2 parity test also enumerates the `arb` command table and fails when:

- a non-exempt parity row has no command, or more than one;
- a command names a parity row that doesn't exist;
- a command is neither tied to a row nor marked `cli-only`;
- a logical argument lacks a complete mapping to its MCP schema and REST destination. Compare logical arguments after declared transport conversions (JSON-string to object, file/stdin/env secret sources, positional identifiers); CLI flags are intentionally not identical to MCP fields. Global output/server flags and safe input-source controls are declared CLI extensions; list windows map to the additive phase-2 logical schema arguments. Settings request renames in phase 5 must update the mapping atomically without changing CLI flags.

**Temporary allowance:** the `interactive_send_message` row may have no command until phase 4 delivers the waiting `arb interactive send`. Phase 4 removes the allowance.

### 3.12 Import-boundary rows

`adapter/restclient`, `adapter/arbcli` and `cmd/arb` must not import `domain/`, `adapter/http`, `adapter/mcp`, `adapter/sqlite`, `adapter/apimap`, or any other server adapter. Allowed module imports are `adapter/apidto`, `adapter/apiparity`, `adapter/buildinfo`, `adapter/restclient` and `adapter/arbcli`.

## 4. Data flow

```
argv → Cobra tree (generated from command table)
     → local validation ──fail──► stderr {error: USAGE}, exit 2 (no request)
     → server selection (flag > env > config file > default) + CA + ARB_TOKEN
     → GET /health → apiVersion check ──unsupported/missing──► exit 1
     → build request from apiparity row (method, path) + table entry (args → path/query/body)
     → restclient → raw body + status
         2xx  → validate JSON → stdout (terminal: indent; redirected: compact; --table; --quiet) → 0
         else → stderr {error:{code,message,status}} → exit by status
     transport failure → stderr {error: UNREACHABLE, names URL} → exit 6
```

## 5. Data Provenance

| Leaf input | Existing producer (`file:symbol`) or explicit dependency |
|---|---|
| Logical capability schemas and descriptions | `adapter/mcp/register.go:RegisterAllTools` and `Register*Tools` declarations in `adapter/mcp/tools_*.go`; safe CLI conversions are specified in §3.3/§3.5 |
| Route methods/paths, canonical result bodies, quiet IDs, API version | **PLANNED PRODUCERS DEP-PARITY:** phase 2 tasks 1 (health), 3–12 (authorized routes), 13 (registry) and 14–15 (real-router parity proofs). Existing source routes are `adapter/http/server.go:NewRouterFromDeps`; domain/handler leaf producers are phase 1 §5 and phase 2 §5 |
| DTO and CLI build version | **PLANNED PRODUCERS DEP-SHARED:** phase 1 task 1 creates buildinfo; tasks 3–4 create apidto/apimap. Existing metadata is `cmd/arbitron/version.go:version`, `commit`, `date`, stamped by `Makefile:DIST_LDFLAGS` |
| Error message/code and HTTP status | `adapter/http/errors.go:ErrorResponse`, `WriteError`; response status from `net/http`. REST's envelope is flat; CLI's envelope is specified in §3.9 |
| Default local URL | `adapter/config/loader.go:defaults` supplies port 8080; CLI policy selects `http://localhost:8080` |
| Invocation arguments, documents, content, typed inputs, environment, config path, streams and terminal state | Operator/process inputs in §3.5–§3.7, read by the new CLI composition root. **PLANNED PRODUCERS DEP-CLI:** phase 3 tasks 1–5 create client, output, config, runner and input resolvers; tasks 6–9 feed all table sources; task 10 wires process args/env/streams/terminal/buildinfo and proves the built binary; task 11 guards live coverage and imports |
| CA certificate bytes and trust roots | Operator path from `--ca-cert`/`ARB_CA_CERT`/config; standard-library `crypto/x509:SystemCertPool`, `CertPool.AppendCertsFromPEM`; loader/TLS wiring is DEP-CLI. No skip-verification source is permitted |
| Bearer credential | Process environment `ARB_TOKEN` only, consumed by DEP-CLI; never stored or accepted as a flag value |
| Connection and other secret values | Operator file/stdin/environment/document per §3.5; existing sinks `domain/provider/connection_service.go:ConnectionService.Create`, `UpdatePatch`; `domain/settings/service.go:Service.Update`; `domain/config/settings.go:SettingsStore.SetTeams` |
| Explicit list pages | **PLANNED PRODUCER DEP-PAGING:** phase 2 task 2 owns every retained list window (including trace/history/interventions, audit, connection models, group list and per-scope @lib lists); phase 3 tasks 5–8 validate limit >= 1 / offset >= 0 and bind those exact logical arguments. Omitted windows retain the full legacy defaults; forwarding ignored query strings is not support |
| Interactive history | **PLANNED PRODUCERS DEP-INTERACTIVE:** phase 2 tasks 10–12 provide persistent turns, service-authorized history and lifetime/root wiring; current implementation is `adapter/mcp/tools_interactive.go:interactiveGetHistoryHandler` |
| Token-tool scope and output | **RESOLVED OWNER DECISION DEP-TOKEN-POLICY (2026-12-04, option A):** no `arb token` command, ever; the three token rows carry `CLIExclusion: "spec non-goal: token management"` and are the only rows allowed to lack a command (phase 3 task 11). The CLI never prints a token |
| Real-router CLI fixtures | `cmd/arbitron/started_domain_test.go:initStartedDomain`; `cmd/arbitron/main.go:domainStack.httpDeps`; phase 3 task 6 produces the in-process driver used by command-family tests; task 10 tests cmd/arb against that real router |

Named producer tasks close the planning provenance chain, not implementation or release verification. Execute upstream tasks before consumers; owner decisions listed in the README are resolved; any newly discovered permission, behavior or retained-test contradiction must still be surfaced. Generic requests and composites share RunContext.Handshake; composites initialize the client lazily after local validation, while help/discovery read no server config.

**RESOLVED OWNER DECISION DEP-SECRET-OUTPUT (2026-12-04, option A):** GET/PUT `/api/v1/system/settings` return `catalogUrl` redacted by `apimap.SystemSettings` (phase 2 task 3), so `arb system settings get|update` print the server's redacted value; phase 3 task 8 asserts a catalog query token never reaches stdout or stderr.

### Deferred to plans

- `cmd/arb` wiring: environment, streams, terminal detection, exit.
- Command-table entries for every discovered retained row (currently 80, with interactive send deferred to phase 4), verified dynamically; the only rows without a command are the three token rows under the permanent DEP-TOKEN-POLICY CLI exclusion, pinned explicitly, never omitted silently.
- Promoting a YAML parser to a direct dependency for the config file, if the one chosen is currently indirect.
- `--table` column choices per command. These are not a contract.
- Exact `arb commands --json` field names, pinned by a golden test.
- A test helper that runs the `arbcli` root in-process against an `httptest` server serving the real router.

The `workflow_get` parity binding selects phase 2 task 8's additive `GET /workflows/{name}?result=json`: flat manifest plus the retained arrangement summary. The unqueried legacy manifest route stays unchanged. CLI tests must assert `arrangement.savedRevision` is supplied by the live layout summary, not invented by a client fixture.

## 6. Integration seams

- **Consumes:** phase-2 REST routes, `/health`, `apiparity`; phase-1 `apidto` and `buildinfo`.
- **New:** `cmd/arb`, `adapter/restclient`, `adapter/arbcli`.
- **Test seam:** `cmd/arbitron` tests build the real router with `initStartedDomain` + `ds.httpDeps()` behind `httptest`, and drive `arbcli` in-process with injected streams and environment.
- **No server changes** in this phase.

## 7. Error handling

- Usage errors are caught locally and exit 2 with no network traffic.
- Every non-2xx response maps to an exit code by status (§3.9). The REST error code is preserved in the stderr envelope.
- An unparseable 2xx JSON body → exit 1, code `INTERNAL`. For non-2xx responses, preserve the status-derived exit even when the body is empty, HTML or malformed; emit a safe fallback error rather than dumping the response.
- Connection failures and 5xx → exit 6, naming the server URL tried.
- An unsupported or unknown server version → exit 1, naming both versions.
- Secret material is never echoed in any of these paths.

## 8. Testing — STRICT TDD (all five categories required)

Write each behavior test first, observe the intended failure, implement minimally, then refactor green. Each command gets an end-to-end test against an `httptest` server running the **real router** (not mocks). It asserts the request sent, the stdout JSON, the stderr error shape and the exit code.

- **Happy path:** `workflow create --file` creates a workflow. `workflow list` and `workflow get` preserve REST's JSON values. `instance trigger --quiet` prints only the instance id. `profile` and `connection` create, list and get work. `interactive history` prints the conversation.
- **Success:** terminal output is re-indented, and piped output is compact JSON with the same values and preserved numeric lexemes as REST. `--table` renders without error for every list and get command. `arb commands --json` lists every command, with markers. Every command's `--help` is non-empty. The parity test passes with the `arb` column (apart from the one temporary allowance).
- **Failure:** 404 → 3, 403 → 4, 409 → 5, 400 → 5, 401 → 4 with a safe diagnostic. Usage errors exit 2 with **zero** requests seen by the test server. No `--api-key` value flag exists. A secret never appears on stdout or stderr. A command missing a logical argument mapping fails the parity test, while file/env/positional conversions are accepted. No secret-bearing webhook/extra/URL value flag exists; submitted secrets are absent from diagnostics.
- **Error:** server unreachable → 6, with the URL in the message. 5xx → 6. Malformed error bodies keep the status exit (HTML 403 → 4; HTML 503 → 6); malformed success JSON → 1. A missing or older `apiVersion` → 1, naming both versions. A newer `apiVersion` is accepted. An unreadable CA file or secret file → 2. A private-CA TLS server fails without the supplied CA and succeeds with it; no insecure-skip flag exists. The environment token reaches HTTP requests without appearing in output; websocket transport tests arrive in phase 4.
- **Edge case:** `--file -`, `--inputs-json -` and `--api-key-file -` read stdin; conflicting stdin consumers are a usage error before any request. `--input` overrides the same key from `--inputs-json`. `--inputs-json @file` works, and invalid JSON → 2. The config file may be missing (defaults apply) or malformed (exit 2, naming the file). `XDG_CONFIG_HOME` set and unset. The full server precedence chain. `--limit` and `--offset` pass through with no automatic paging. An invalid RFC 3339 time → 2. Identifiers needing URL escaping. An empty list body renders as REST returns it.
