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
- Output: raw JSON body, terminal re-indent, `--table`, `--quiet`.
- Error envelope on stderr and the exit-code contract (codes 0–6; 7 and 8 arrive in phase 4).
- Server selection, the extra CA certificate, the optional environment token.

Out of scope for this phase:

- `instance watch`, `system watch`, the waiting `interactive send`, and `workflow check-refs`. These are phase 4.
- `make dist` and `install.sh`. That is phase 4.
- Docs. That is phase 4.

## 2. Existing architecture this phase extends

- `cmd/arbitron` is a Cobra composition root. Cobra (`github.com/spf13/cobra`) and `nhooyr.io/websocket` are already in `go.mod`. A YAML parser is available (`gopkg.in/yaml.v3`, currently indirect; `knadh/koanf/parsers/yaml` direct).
- REST errors use the envelope from `adapter/http/errors.go`: an `error` object with `code` and `message`.
- The server's default listen port is 8080 (`adapter/config/loader.go:26`).
- Phase 2 provides `adapter/apiparity` (one row per tool with method and path, or an exemption), `/health` with `apiVersion`, and the REST parity routes.
- MCP tool argument definitions (names, required flags, descriptions) are the `gomcp.NewTool(...)` declarations in `adapter/mcp/tools_*.go`.

## 3. Components

### 3.1 `cmd/arb` — composition root

It builds the root command from `adapter/arbcli`, injecting the build-info version, the process environment, stdin, stdout and stderr, and terminal detection. It contains no command logic. It exits with the code `arbcli` returns.

### 3.2 `adapter/restclient` — REST client (HTTP)

- It resolves the base URL and appends `/api/v1`.
- TLS uses the system trust store plus an optional extra CA certificate. **There is no option to skip verification.**
- If `ARB_TOKEN` is set in the environment, it sends it as a bearer `Authorization` header. It never reads a token from a flag and never stores one.
- It returns the **raw response body**, the status, and the decoded REST error envelope for non-2xx responses.
- Transport failures are reported as "unreachable", carrying the URL it tried.
- It offers a typed health call, decoding `apidto`'s health type.
- It never retries and never caches.

### 3.3 `adapter/arbcli` — command table

One entry per command. Each entry declares:

- the noun path and verb (nouns in kebab-case, mapped one-to-one from MCP tool names, e.g. `workflow_group_upsert` → `arb workflow group upsert`);
- the **parity row** it implements, by MCP tool name, or a **marker**: `composite` (hand-written, still tied to a parity row) or `cli-only` (no parity row: `version`, `commands`; in phase 4 also `instance watch`, `system watch` and `workflow check-refs`);
- its arguments: the MCP argument name, its type, whether it is required, its description, and where it goes. The location is one of: positional (the identifying argument: workflow name, instance id, profile alias, connection name, schedule id, token id), path parameter, query parameter, JSON body field, or a special input kind (§3.5);
- for create and trigger commands, the response field that `--quiet` prints.

The HTTP method and path are **not** in the entry. They come from the parity row, so a route is recorded only once.

**Flags are derived from the table, never hand-typed per command.** A flag's name is the MCP argument name in kebab-case (`newName` → `--new-name`, `base_url` → `--base-url`).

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
- **Trigger inputs:** `--input key=value` (repeatable; string values) and `--inputs-json '<json>'` or `--inputs-json @file.json` (typed values). Both may be given; `--input` wins key by key. The result fills the `instance_trigger` `variables` argument.
- **Secrets** (`connection create/update` `api_key`): `--api-key-file <path>`, `--api-key-file -` for stdin, or the `ARB_API_KEY` environment variable. A secret argument **has no value flag**. Secrets never appear in output, error messages, usage text or debug output.
- **Times:** RFC 3339, validated locally. An invalid time is a usage error (exit 2).
- **Listing:** `--limit` and `--offset` are passed through as-is. There is no automatic paging.

### 3.6 Output

- **Default:** the REST response body on stdout. When stdout is a terminal, the raw body is **re-indented**, not decoded and re-encoded. When redirected, the body is written **unchanged**.
- **`--table`:** list and get commands decode the body as generic JSON and render a plain, uncoloured table. The columns are an implementation choice and **not a contract**.
- **`--quiet`:** create and trigger commands print only the identifier, read from the field the table entry declares, using the matching `apidto` type. A shape change to that type breaks `arb`'s build, not its users.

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
- `arb version` prints the CLI's build-info version and the server's version. It exits 0 when the server is supported, 1 when it is not, and 6 when the server is unreachable. In every case it prints the CLI's own version **(my call)**.
- `arb commands` and `--help` send no request.

### 3.9 Errors and exit codes

On error, stderr gets one JSON object: `error` with `code`, `message` and `status`. The code is the REST error code when the server sent one. Errors that `arb` itself detects use its own codes **(my call)**: `USAGE`, `UNREACHABLE` (the message names the URL it tried), `INCOMPATIBLE_SERVER`, `INTERNAL`.

| Exit | When |
|---|---|
| 0 | 2xx |
| 1 | Unexpected error, unparseable response, or unsupported server version |
| 2 | Invalid usage (no request sent) |
| 3 | 404 |
| 4 | 401, 403. For 401 the message says `arb` supports local mode only |
| 5 | 400, 409, 422, and any other 4xx **(my call)** |
| 6 | Connection failure, or any 5xx (including 501 and 503) |

Exit codes 7 and 8 are added in phase 4.

### 3.10 `arb commands --json`

It prints the whole command tree, read from the command table: for each command, its path, description, positional arguments, flags (name, type, required, description), input kinds, and marker (`composite` or `cli-only`, when present). This is enough for an agent to learn the CLI in one call.

### 3.11 Parity test: `arb` column

The phase-2 parity test also enumerates the `arb` command table and fails when:

- a non-exempt parity row has no command, or more than one;
- a command names a parity row that doesn't exist;
- a command is neither tied to a row nor marked `cli-only`;
- **(my call)** a command's argument set (names and required flags) differs from the MCP tool's input schema. This keeps the table from drifting from MCP without importing MCP into `arb`.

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
         2xx  → stdout (terminal: re-indent; redirected: as-is; --table; --quiet) → exit 0
         else → stderr {error:{code,message,status}} → exit by status
     transport failure → stderr {error: UNREACHABLE, names URL} → exit 6
```

## 5. Data Provenance

| Input | Producer that feeds it in production |
|---|---|
| REST method and path per command | `adapter/apiparity` rows (phase 2) |
| Argument names, required flags, descriptions | `arbcli` command table, checked by the parity test against the MCP tool declarations in `adapter/mcp/tools_*.go` |
| Response bodies | REST handlers using `apimap`/`apidto` (phases 1–2) |
| Identifier for `--quiet` | Create and trigger response types in `adapter/apidto` (phases 1–2) |
| `apiVersion`, server `version` | `GET /api/v1/health` (phase 2) |
| CLI version | `adapter/buildinfo` (phase 1), stamped by ldflags |
| Server URL | `--server`, `ARB_SERVER`, config file, or the default (matching `adapter/config/loader.go:26`) |
| Extra CA certificate | `--ca-cert`, `ARB_CA_CERT`, or config file `ca_cert` |
| Bearer token | `ARB_TOKEN` environment variable only |
| Connection secret | `--api-key-file` (path or stdin) or `ARB_API_KEY` |
| Documents and file content | `--file` path or stdin |
| Trigger inputs | `--input` and `--inputs-json` (inline or `@file`) |
| Interactive history | `GET /instances/{id}/interact/history` (phase 2) |

There are no unresolved dependencies.

### Deferred to plans

- `cmd/arb` wiring: environment, streams, terminal detection, exit.
- The 78 command-table entries, each verified by the parity test.
- Promoting a YAML parser to a direct dependency for the config file, if the one chosen is currently indirect.
- `--table` column choices per command. These are not a contract.
- Exact `arb commands --json` field names, pinned by a golden test.
- A test helper that runs the `arbcli` root in-process against an `httptest` server serving the real router.

## 6. Integration seams

- **Consumes:** phase-2 REST routes, `/health`, `apiparity`; phase-1 `apidto` and `buildinfo`.
- **New:** `cmd/arb`, `adapter/restclient`, `adapter/arbcli`.
- **Test seam:** `cmd/arbitron` tests build the real router with `initStartedDomain` + `ds.httpDeps()` behind `httptest`, and drive `arbcli` in-process with injected streams and environment.
- **No server changes** in this phase.

## 7. Error handling

- Usage errors are caught locally and exit 2 with no network traffic.
- Every non-2xx response maps to an exit code by status (§3.9). The REST error code is preserved in the stderr envelope.
- An unparseable success or error body → exit 1, code `INTERNAL`.
- Connection failures and 5xx → exit 6, naming the server URL tried.
- An unsupported or unknown server version → exit 1, naming both versions.
- Secret material is never echoed in any of these paths.

## 8. Testing — STRICT TDD (all five categories required)

Each command gets an end-to-end test against an `httptest` server running the **real router** (not mocks). It asserts the request sent, the stdout JSON, the stderr error shape and the exit code.

- **Happy path:** `workflow create --file` creates a workflow. `workflow list` and `workflow get` return REST's body unchanged. `instance trigger --quiet` prints only the instance id. `profile` and `connection` create, list and get work. `interactive history` prints the conversation.
- **Success:** terminal output is re-indented, and piped output is byte-identical to the REST body. `--table` renders without error for every list and get command. `arb commands --json` lists every command, with markers. Every command's `--help` is non-empty. The parity test passes with the `arb` column (apart from the one temporary allowance).
- **Failure:** 404 → 3, 403 → 4, 409 → 5, 400 → 5, 401 → 4 with the local-mode message. Usage errors exit 2 with **zero** requests seen by the test server. No `--api-key` value flag exists. A secret never appears on stdout or stderr. A command whose arguments drift from its MCP tool fails the parity test.
- **Error:** server unreachable → 6, with the URL in the message. 5xx → 6. A garbage error body → 1. A missing or older `apiVersion` → 1, naming both versions. A newer `apiVersion` is accepted. An unreadable CA file or secret file → 2.
- **Edge case:** `--file -` and `--api-key-file -` read stdin. `--input` overrides the same key from `--inputs-json`. `--inputs-json @file` works, and invalid JSON → 2. The config file may be missing (defaults apply) or malformed (exit 2, naming the file). `XDG_CONFIG_HOME` set and unset. The full server precedence chain. `--limit` and `--offset` pass through with no automatic paging. An invalid RFC 3339 time → 2. Identifiers needing URL escaping. An empty list body renders as REST returns it.
