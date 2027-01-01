# Focus Areas — arb CLI (single-system reviews)

Each row traces one behaviour from entry to sink across transports. Shared helpers are checked on their named sub-path; tables, mappings, guards and docs are folded into their consumers. Rows are ordered by consequence.

**Budget:** 12 areas × 2 lenses + 6 paired seams = **30 minimum passes**; 500 × 0.35 = **175**; 30 ≤ 175. No deferrals.

## Single-System Reviews

| # | Focus Area | Risk | Review 1 Status | Review 2 Status |
|---|---|---|---|---|
| 1 | Interactive messages return their own durable completed or failed turn across REST, MCP and arb | high | [x] | [x] |
| 2 | Commands build the bound REST request and return canonical results or safe coded failures without exposing secrets | high | [x] | [x] |
| 3 | Connection, profile, catalog and settings reads redact credentials, and a redacted value never overwrites a stored secret | high | [x] | [x] |
| 4 | Instance reads and lifecycle controls give one canonical answer over REST, MCP and arb while hiding other users' private runs | high | [x] | [x] |
| 5 | Workflow administration (archive, publish, visibility, transfer, rename, copy, duplicate, delete, audit, groups) is authorised and lands once | high | [x] | [x] |
| 6 | Workflow and @lib content CRUD preserves authorization, exact REST scan scope and canonical reads | high | [x] | [x] |
| 7 | arb uses the selected server with verified TLS and rejects unsupported API versions | high | [x] | [x] |
| 8 | System queue, Teams and config administration is admin-gated and changes what queue admission enforces | high | [x] | [x] |
| 9 | Notifications, schedules, users and tokens keep their owner scoping across REST, MCP and arb | high | [x] | [x] |
| 10 | arb instance watch and system watch stream visible events to a documented exit under the shared reconnect policy | med | [x] | [x] |
| 11 | arb workflow check-refs reads every visible workflow and @lib and reports removed tools and obsolete fields without writing | med | [x] | [x] |
| 12 | arb is built, released, installed and verified beside arbitron with matching version stamps | med | [x] | [x] |

---

### Area 1 — Interactive messages return their own durable completed or failed turn across REST, MCP and arb

- **Promise:** An interactive message is accepted as a durable turn (migration 041) that runs detached from the request until it completes or fails with a stable code; turns left pending by a crash are failed `TURN_INTERRUPTED` at boot, week-old finished turns are pruned, and shutdown joins running turns before the database closes. MCP `interactive_send_message` returns the captured turn result. `arb interactive send <id>` posts the message, then by default waits on the accepted turn and prints the completed assistant reply; `--no-wait` prints the 202 receipt; `--timeout` exits 8; a failed turn or ended run exits non-zero with the turn's code. History stays separate.
- **Entry:** `adapter/http/interactive_turn_handler.go:InteractiveTurnHandler.Send` (POST `/instances/{id}/interact/messages`); second entry `adapter/mcp/tools_interactive.go` (`SendMessageSync`); boot entry `cmd/arbitron/interactive_turns.go:startInteractiveTurns`. `adapter/arbcli/interactive_send.go:runInteractiveSend`.
- **Sink:** the `interactive_turns` row written by `adapter/sqlite/interactive_turn_repo.go:InteractiveTurnRepo.Complete` / `Fail` / `FailPending`, and its projection by `InteractiveTurnHandler.Turn` (GET `/instances/{id}/interact/turns/{turnId}`). stdout (the turn result or receipt) and the exit code from `turnFailure` / `stopError`.
- **Files:**
  1. `domain/engine/interactive_turns.go`
  2. `domain/engine/conversation.go`
  3. `domain/instance/interactive_turn.go`
  4. `adapter/sqlite/interactive_turn_repo.go`
  5. `adapter/sqlite/migrations/041_interactive_turns.up.sql`, `041_interactive_turns.down.sql`
  6. `adapter/http/interactive_turn_handler.go`, `adapter/http/interactive_handler.go`, `adapter/http/stream_handler.go`
  7. `adapter/apimap/interactive.go`, `adapter/apimap/interactive_errors.go`, `adapter/apidto/interactive.go`
  8. `adapter/mcp/tools_interactive.go`
  9. `cmd/arbitron/interactive_turns.go`, `cmd/arbitron/model_dependencies.go`, `cmd/arbitron/main.go`
  10. `adapter/http/server.go` (route registration of the turn handler)
  11. Tests: `cmd/arbitron/interactive_turns_test.go`, `cmd/arbitron/interactive_turns_e2e_test.go`, `cmd/arbitron/interactive_turn_store_wiring_test.go`, `cmd/arbitron/mcp_interactive_wiring_test.go`, `adapter/sqlite/interactive_turn_repo_test.go`, `adapter/sqlite/interactive_turn_empty_test.go`, `adapter/http/interactive_turn_handler_test.go`, `adapter/mcp/tools_interactive_test.go`, `adapter/mcp/tools_interactive_abandon_test.go`
  12. `adapter/arbcli/interactive_send.go`, `reconnect.go`, `watchctx.go`, `composite_session.go`
  13. `adapter/restclient/client.go`, `adapter/restclient/websocket.go`
  14. `adapter/apidto/interactive.go` (`InteractiveTurnReceipt`, `InteractiveTurnResult`)
  15. `adapter/http/interactive_turn_handler.go` (receipt production and result lookup)
  16. Tests: `adapter/arbcli/interactive_send_test.go`, `interactive_send_validation_test.go`, `p4_helpers_send_test.go`, `p4_helpers_test.go`, `cmd/arbitron/arb_interactive_send_e2e_test.go`, `cmd/arbitron/parity_interactive_expectations_test.go`

- **Folded in:**
  1. Commit 3483236a "continue completed sessions during receipt storage outages" — `domain/engine/conversation.go`: check a turn-store write failure after the model replied does not lose the reply or wedge the session.
  2. `cmd/arbitron/interactive_turns.go:interactiveTurnRetention` (7 days) and `interactiveTurnShutdownTimeout` (10 s) — check both constants are what prune and join use.
  3. `adapter/apimap/interactive_errors.go` — the turn failure code to REST status mapping.
  4. Commit 9f11b66a "a fake server's frame the client no longer needs is not a failure" — test-only; check the fake no longer hides a real late-frame bug in `interactiveSend.ignored`.
  5. `adapter/arbcli/interactive_send.go:turnPollInterval` (1 s).
  6. Seeded item 13 client send and former paired row 1: receipt validation and turn-result polling are consumers of the durable result, so read both sides in this area.

- **Review 1 — wiring lens:**
  1. `cmd/arbitron/main.go:domainStack.httpDeps` — The store is constructed and injected at the root: `cmd/arbitron/main.go` `turnRepo := adaptsqlite.NewInteractiveTurnRepo(db)` then `turnService.SetTurnStore(turnRepo)` (the type assertion refuses a conversation handler that cannot record turns). Confirm `ds.interactiveTurns` reaches both `httpDeps().InteractiveTurns` and `mcpDeps().InteractiveTurns`.
  2. `cmd/arbitron/interactive_turns.go:startInteractiveTurns` — `startInteractiveTurns` runs before the HTTP server accepts requests (`cmd/arbitron/model_dependencies.go:56`) and calls `SetLifetimeContext` with the server's lifetime context, not `context.Background()`; `waitInteractiveTurns` is called in `domainStack.close` before the DB closes (`cmd/arbitron/main.go:411`).
  3. `domain/engine/interactive_turns.go:AcceptMessage` — `AcceptMessage` writes the pending row before returning 202 (`recordAcceptedTurn`), and `runAcceptedTurn` persists completion or attempts failTurn on an error, including a failed completion write; demonstrate with `cmd/arbitron/interactive_turns_e2e_test.go`.
  4. `domain/engine/interactive_turns.go:SendMessageSync` — MCP `interactive_send_message` uses `SendMessageSync` on the same service and returns the stored turn's result (not the latest history message); `cmd/arbitron/mcp_interactive_wiring_test.go`.
  5. `domain/engine/interactive_turns.go:TurnResult` — `GET …/interact/turns/{turnId}` reads the row through `TurnResult`, scoped by instance id, with visibility via `viewableInstance`.
  6. `adapter/arbcli/interactive_send.go:runInteractiveSend` — The send uses the parity row's two bindings (`accept` POST and `result` GET) from `adapter/apiparity/rows.go`, not hardcoded paths.
  7. `adapter/arbcli/interactive_send.go:interactiveSend.readTurn` — The wait reads the turn by the receipt's `turnId` (`readTurn`), and uses the instance stream only as a wake-up, with polling as the fallback.
  8. `adapter/arbcli/interactive_send.go:runInteractiveSend` — `--no-wait` prints the receipt and exits 0; the default prints the completed result; demonstrate both against the real stack (`cmd/arbitron/arb_interactive_send_e2e_test.go`).
  9. `adapter/arbcli/interactive_send.go:interactiveSendInput` — Message content comes from the positional or `--file <path|->` (`interactiveSendInput`), and empty content is a usage error.
  10. `adapter/arbcli/interactive_send.go:interactiveReceipt` checks 202, accepted=true, matching instanceId and nonempty turnId; readTurn consumes that row from `adapter/http/interactive_turn_handler.go:Turn`, not history (former paired row 1).

- **Review 2 — failure lens:**
  1. `cmd/arbitron/interactive_turns.go:startInteractiveTurns` — Process killed mid-turn: the row stays `pending` and the next boot's `FailPending` fails it with the `ClassifyTurnFailure(context.Canceled)` code; test in `cmd/arbitron/interactive_turns_test.go`. A boot whose `FailPending` errors must refuse to start, not serve with stale pending rows.
  2. `domain/engine/interactive_turns.go:WaitDetachedTurns` — Shutdown with a turn still running: lifetime context cancelled, `WaitDetachedTurns` bounded by 10 s, verify outcome writes finish before db.Close or explicitly account for a turn outliving the timeout; do not assume logging joins it.
  3. `domain/engine/interactive_turns.go:runAcceptedTurn` — Turn-store write fails after the model replied (`completeTurn` error): the session must continue (3483236a) and a permanent receipt-store outage may leave a logged pending row for restart recovery, never a fabricated success; the repository’s pending-state condition must refuse double completion.
  4. `domain/engine/conversation.go:claimTurn` permits one in-flight turn per instance: concurrent sends yield one accepted row and a conflict, with the guard released after failure.
  5. `domain/engine/interactive_turns.go:TurnResult` — Another user's instance or an unknown turn id returns not-found (`ErrTurnNotFound`) without revealing existence; empty content and a non-interactive instance are rejected before a row is written.
  6. `adapter/sqlite/interactive_turn_repo.go:DeleteFinishedBefore` — Prune boundary: `DeleteFinishedBefore` never deletes `pending` rows.
  7. `adapter/arbcli/watchctx.go:stopError` — Timeout before completion: exit 8, and the turn keeps running server-side (it is not cancelled by the client leaving).
  8. `adapter/arbcli/interactive_send.go:turnFailure` — Turn fails (upstream error, `TURN_INTERRUPTED` after a server restart): non-zero exit with the turn's code (`turnFailure`).
  9. `adapter/arbcli/interactive_send.go:interactiveSend.runEnded` — The run ends or is cancelled while waiting (`runEnded`): the wait stops with exit 7 instead of polling to the timeout.
  10. `adapter/arbcli/interactive_send.go:interactiveSend.wait` re-reads after reconnect and never reposts an uncertain acceptance; inspect polling during reconnect waits rather than assuming it runs concurrently.
  11. `adapter/arbcli/interactive_send.go:interactiveReceipt` — A 202 with no `turnId`, or a malformed receipt (`interactiveReceipt`): exit 1 with a clear message, not an infinite wait.
  12. `domain/engine/conversation.go:EndSession` / AbandonSession reject an in-flight turn with conflict. Distinguish rejected interventions from accepted engine cancellation; lifecycle ordering is the separate Area 4 seam.

- **Seed evidence:**
  1. `grep -rn 'InteractiveTurns' cmd adapter` → `cmd/arbitron/main.go:468` (MCP), `:512` (HTTP), `adapter/http/server.go:436` `NewInteractiveTurnHandler(d.InteractiveTurns)`, `adapter/mcp/tools_interactive.go:148` `SendMessageSync`.
  2. `grep -rn 'ClassifyTurnFailure'` → `domain/engine/interactive_turns.go:72` (definition, `:350` failTurn), `cmd/arbitron/interactive_turns.go:28` (boot recovery), `adapter/http/stream_handler.go:262` (websocket), `adapter/mcp/tools_interactive.go:66`: one classifier across all three paths.
  3. Mutation survivors `harden:domain/engine/interactive_turns.go` (L59 ARITHMETIC_BASE on `turnStoreTimeout`; L75, L254 and L325 CONDITIONALS_NEGATION in `ClassifyTurnFailure`, `History` and `interruptedCause`: not pinned), and from `harden:other`: `cmd/arbitron/interactive_turns.go` L14 and L17 (retention and shutdown-timeout constants are not asserted).
  4. `adapter/apiparity/rows.go` `interactive_send_message` row: `POST /instances/{id}/interact/messages` (`ResultAccepted`, role `accept`) and `GET /instances/{id}/interact/turns/{turnId}` (role `result`).
  5. `adapter/arbcli/interactive_send.go:124` `interactiveReceipt`, `:246` `readTurn`, `:277` `runEnded`, `:306` `turnFailure`.
  6. Mutation survivors `harden:adapter/arbcli/interactive_send.go` (L110 boundary, L138, L140, L240, L251, L312).

### Area 2 — Commands build the bound REST request and return canonical results or safe coded failures without exposing secrets

- **Promise:** A command line is validated and converted to its bound REST request, including typed inputs and secret sources. Success becomes JSON, table or quiet output; REST/MCP errors preserve classified domain codes and arb returns documented exits. Secret values are registered before diagnostics. Inventory, registry/shape guards and documentation validate this same path.
- **Entry:** `cmd/arb/main.go:runMain` → `adapter/arbcli/runner.go:Run`; domain errors enter `adapter/http/api_errors.go:writeClassifiedError` or `adapter/mcp/errors.go:ToolError` from resource handlers.
- **Sink:** `adapter/restclient/client.go:Client.Do` sends the request; `adapter/arbcli/runner.go:RunContext.Emit` / `Fail` write stdout/stderr and process exits. HTTP WriteError and MCP ToolErrorCode write the server envelopes. Registry tests are evidence for these paths, not another runtime sink.
- **Files:**
  1. `adapter/arbcli/secrets.go`
  2. `adapter/arbcli/inputs.go`
  3. `adapter/arbcli/commands_admin.go`
  4. `adapter/arbcli/runner.go` (`Emit`, `Fail`)
  5. `adapter/arbcli/errors.go`
  6. `adapter/arbcli/server.go` (`EnvToken`, `EnvAPIKey`)
  7. `cmd/arb/main.go`
  8. Tests: `adapter/arbcli/secrets_test.go`, `adapter/arbcli/inputs_test.go`, `adapter/arbcli/commands_admin_test.go`, `cmd/arbitron/arb_admin_commands_e2e_test.go`
  9. `adapter/apimap/classify.go`, `classify_phase2.go`, `interactive_errors.go`
  10. `adapter/http/api_errors.go`, `adapter/http/errors.go`
  11. `adapter/mcp/errors.go`, `workflow_errors.go`, `admin_errors.go`, `provider_errors.go`, `helpers.go`
  12. `adapter/restclient/client.go` (`decodeEnvelope`, `UnreachableError`)
  13. `adapter/arbcli/errors.go`, `exitcodes.go`, `runner.go` (`Fail`)
  14. Tests: `adapter/apimap/classify_test.go`, `classify_phase2*_test.go`, `classify_connection_test.go`, `adapter/http/error_classifier_delegation_test.go`, `adapter/http/error_log_safety_test.go`, `adapter/http/api_errors_internal_test.go`, `adapter/mcp/errors_test.go`, `errors_guard_test.go`, `errors_helpers_test.go`, `errors_internal_test.go`, `tools_instance_codes_test.go`, `tools_token_user_codes_test.go`, `adapter/arbcli/errors_test.go`, `exitcodes_test.go`
  15. `adapter/arbcli/command.go`, `runner.go`, `inputs.go`, `composite_args.go`, `composite_session.go`, `output.go`, `table_output.go`, `commands_cli.go`
  16. `adapter/apiparity/parity.go` (`Binding`, `Lookup`)
  17. `adapter/apimap/window.go`, `adapter/http/api_errors.go` (`parseWindow`), `adapter/mcp/window.go`
  18. `adapter/restclient/client.go`
  19. Tests: `adapter/arbcli/command_test.go`, `runner_test.go`, `runner_regression_test.go`, `inputs_test.go`, `composite_args_test.go`, `output_test.go`, `table_output_test.go`, `commands_cli_test.go`, `cmd/arbitron/arb_cli_e2e_test.go`, `arb_binary_e2e_test.go`, `arb_root_e2e_test.go`, `list_window_rest_test.go`, `list_window_records_test.go`, `parity_window_cases_test.go`, `adapter/apimap/window_test.go`, `adapter/mcp/tools_list_window_test.go`
  20. `adapter/apiparity/parity.go`, `rows.go`, `rest_only.go`, `removed_tools.json`
  21. `adapter/mcp/register.go`, `server.go`, `deps.go`, `helpers.go`; deleted `adapter/mcp/subscriptions.go`, `adapter/mcp/tools_streaming.go`
  22. `adapter/http/server.go`
  23. `adapter/arbcli/command.go` (`validateTable`)
  24. `adapter/importboundary/importboundary.go`
  25. Tests: `cmd/arbitron/parity_table_test.go`, `parity_arb_column_test.go`, `parity_strict_test.go`, `parity_omission_test.go`, `parity_transport_test.go`, `parity_fixtures_test.go`, `mcp_rest_shape_harness_test.go`, `mcp_stdio_shapes_test.go`, `mcp_removed_tools_test.go`, `apimap_wiring_test.go`, `adapter/apiparity/parity_test.go`, `release_notes_test.go`, `removed_rows_test.go`, `adapter/mcp/parity_test.go`, `register_test.go`, `adapter/importboundary/boundary_test.go`, `arbcli_rules_test.go`, `adapter/http/shared_dto_guard_test.go`
  26. `README.md`, `AGENTS.md`
  27. `plugin/skills/workflow-authoring.md`, `workflow-running.md`, `workflow-scheduling.md`
  28. `docs/ideas/arbitron-method.md`, `docs/superpowers/specs/mcp-server-skills-design-phase-2.md`, `-phase-3.md`
  29. Tests: `samples/arb_repairs_doc_test.go`, `tests/release/docs_commands.bats` (command-inventory checks only; rollout/sample coverage is Area 11)

- **Folded in:**
  1. `adapter/arbcli/secrets.go:registerDocumentSecrets` — secret-named fields inside a `--file` file are registered too; check the name rule `isSecretName`.
  2. `adapter/arbcli/secrets.go:trimFileNewline` — a trailing newline from a secret file is trimmed once, never more.
  3. `adapter/arbcli/errors.go:fallbackCode` — the code used when a server reply has no JSON envelope.
  4. `adapter/arbcli/errors.go:localModeHint` appended to auth refusals.
  5. Commit f346a518 "optional limit/offset on retained list tools" (`adapter/mcp/window.go`) — same window rule as REST `parseWindow`.
  6. `adapter/arbcli/output.go:isJSONNumber` — quiet output of a numeric id.
  7. `adapter/importboundary` — `apidto` and `buildinfo` import only the standard library; `arbcli` does not import server packages (`arbcli_rules_test.go`).
  8. Release notes and their compatibility-rule guard are assigned to Area 11; Area 2 checks live MCP tool registration/results for paired row 4.
  9. `adapter/http/shared_dto_guard_test.go` — handlers on parity routes use `apidto` types.
  10. The rollout checklist is assigned to Area 11; install/upgrade guidance is assigned to Area 12.
  11. Seeded item 14 registry, DTO and import guards: `cmd/arbitron/parity_table_test.go:TestParityTable`, `cmd/arbitron/parity_fixtures_test.go:TestParityFixtures` over the per-family mcp_shapes cases, and `adapter/importboundary/importboundary.go:ListDeps`; resource areas retain their own real-service response checks.
  12. Seeded item 17 command documentation, skills and inventory examples: `samples/arb_repairs_doc_test.go:TestRepairedDocsUseRealArbCommands` and `tests/release/docs_commands.bats`; sample scans and rollout obligations are folded into Area 11, installer guidance into Area 12.

- **Review 1 — wiring lens:**
  1. `adapter/arbcli/command.go:validateTable` and `cmd/arbitron/parity_table_test.go:TestParityTable` compare actual commands, registered MCP tools and chi routes with apiparity.Rows; exclusions remain explicit.
  2. `adapter/arbcli/runner.go:runner.execute` → `runner.go:RunContext.BuildRequest` → `inputs.go:buildRequest` → `RunContext.Call` feeds the bound method, escaped path, fixed query and body into restclient.Client.Do. Exercise nested file paths, spaces, Unicode and @lib through the real router (former paired row 7).
  3. `adapter/arbcli/inputs.go:validateArg` / `DerivedFlags` forbid secret value flags; resolveArg dispatches to `secrets.go:readSecret` and registerDocumentSecrets registers sensitive document leaves.
  4. `adapter/arbcli/runner.go:runner.run` registers ARB_TOKEN/ARB_API_KEY before executing and installs redacting writers; `secrets.go:AddSecret` registers file/env values and URL leaves before Emit, Fail, help or watch output.
  5. `adapter/arbcli/inputs.go:inputsValue` preserves --inputs-json types while --input strings override by key; prove the resulting request reaches the real trigger.
  6. `adapter/apimap/classify.go:Classify` / `ClassifyKnown` feed HTTP writeClassifiedError and MCP ToolError/family wrappers; audit direct code writers for intentional validation and documented legacy overrides.
  7. `adapter/arbcli/errors.go:errorFromResponse` preserves server codes and `exitcodes.go:ExitForStatus` supplies exits through RunContext.Fail. Watched outcomes remain in Areas 1 and 12.
  8. `adapter/arbcli/runner.go:RunContext.Emit` feeds redacting writers to WriteJSONValue, WriteTable and quiet output; `cmd/arb/main.go:terminalDetector` selects pretty versus compact JSON.
  9. `adapter/arbcli/commands_cli.go:commandInventory` covers ordinary and CLI-only commands offline; doc tests compare README, AGENTS, plugin skills and examples against it.
  10. `cmd/arbitron/parity_fixtures_test.go:TestParityFixtures` compares, over the cases in `cmd/arbitron/mcp_shapes_*_test.go`, live REST/MCP results with explicit row expectations, narrow volatile masks and no equal-error-only success. `adapter/mcp/register.go:RegisterAllTools` omits removed subscriptions; import/DTO guards remain build gates.

- **Review 2 — failure lens:**
  1. `adapter/arbcli/runner.go:runner.leaf` / positionalArgs reject unknown commands/flags and wrong positional counts with exit 2 before networking; --api-key=value errors must not echo the value.
  2. `adapter/arbcli/secrets.go:readSecret` gives explicit files precedence over env, distinguishes omission from empty-file clear, and trims exactly one LF/CRLF. Missing files and invalid UTF-8 fail without exposing contents.
  3. `adapter/arbcli/secrets.go:AddSecret` / redact have no minimum length: test one-character/overlapping secrets, URL leaves, escaped JSON and chunked writes. The L58 survivor is the sort comparator, not a minimum-length check (G-5).
  4. `adapter/arbcli/inputs.go:planStdin` rejects two consumers such as connection-create --file - plus --api-key-file -; resolveArg rejects malformed JSON, time and negative window inputs before requests.
  5. `adapter/arbcli/exitcodes.go:ExitForStatus` must be pinned at 199/200/299/300/399/400/499/500/599/600 plus 401/403/404 (G-4). `errors.go:asCLIError` handles wrapped cancellation as 130 and unreachable transport as 6.
  6. `adapter/arbcli/errors.go:errorFromResponse` / fallbackCode handle HTML/empty proxy failures without echoing body bytes; `runner.go:RunContext.Fail` redacts a server message quoting submitted keys or URL leaves (former paired row 4). Check safe server messages through MCP ToolError and HTTP connectionErrorMessage too.
  7. `adapter/arbcli/runner.go:RunContext.Emit` rejects missing quiet ids and malformed JSON without panic, handles empty 204 and preserves redaction in table/quiet output.
  8. `adapter/apimap/classify.go:Classify` / ClassifyKnown preserve wrapped-sentinel precedence and private NOT_FOUND versus forbidden-control codes; concrete visibility cases belong to Area 4.
  9. `cmd/arbitron/parity_table_test.go:checkParity` rejects an omitted tool/route; the shape harness rejects type/number drift and incorrect envelopes with explicit JSON-string/numeric-string allowances. `adapter/importboundary/importboundary.go:ListDeps` fails closed if go list fails.
  10. `samples/arb_repairs_doc_test.go:TestNoRemovedToolReferencesInAgentDocs` catches stale bare/prefixed tools; compare command examples and skills with inventory and reject recommendations to pass secrets as value flags.

- **Seed evidence:**
  1. `grep -n 'ARB_TOKEN\|EnvToken\|EnvAPIKey' adapter/arbcli/*.go cmd/arb/main.go` → `adapter/arbcli/server.go:19` `EnvToken = "ARB_TOKEN"`, `:20` `EnvAPIKey = "ARB_API_KEY"`, `adapter/arbcli/errors.go:27` `localModeHint`.
  2. `adapter/arbcli/secrets.go:18` `AddSecret`, `:62` `redact`, `:126` `readSecret`.
  3. Mutation survivors `harden:adapter/arbcli/secrets.go` (L58 CONDITIONALS_BOUNDARY, L137 and L140 CONDITIONALS_NEGATION in `readSecret`): the source-selection branches are not pinned by a test.
  4. `adapter/arbcli/exitcodes.go:21` `ExitForStatus`: 2xx→0, 404→3, 401/403→4, other 4xx→5, 5xx→6, else 1.
  5. `adapter/arbcli/errors.go:74` `errorFromResponse`, `:95` `fallbackCode`.
  6. Mutation survivors `harden:adapter/arbcli/exitcodes.go` (L23 to L31 CONDITIONALS_BOUNDARY and CONDITIONALS_NEGATION: every range boundary), `harden:adapter/mcp/workflow_errors.go` (L136, L148, L150).
  7. `adapter/arbcli/command.go:116` `init` → `validateTable` at `:247`; `:205` `genericBindings(row apiparity.Row)`.
  8. `adapter/arbcli/runner.go:373` `RunContext.Call(ctx, b apiparity.Binding, …)`; `:404` `Emit`; `:429` `Fail`.
  9. Mutation survivors `harden:adapter/arbcli/inputs.go` (L62, L164, L290, L292, L412, L493, L501, L554), `harden:adapter/arbcli/runner.go` (L199, L266-L280 help text), `harden:adapter/arbcli/command.go` (L156, L336), `harden:adapter/arbcli/composite_args.go` (L45, L87, L92), `harden:adapter/apimap/window.go` (11 boundary mutants), and from `harden:other`: `adapter/arbcli/table_output.go` L134.
  10. `adapter/apiparity/rows.go`: 80 rows; `adapter/apiparity/removed_tools.json`: `instance_subscribe`, `instance_unsubscribe`, `system_subscribe`, `system_unsubscribe`.
  11. `adapter/apiparity/rest_only.go`: `/ws` "replaces system_subscribe", `/instances/{id}/ws` "replaces instance_subscribe"; legacy-json, legacy-raw and legacy-no-content rows document the default results kept for the dashboard.
  12. Mutation survivors `harden:adapter/http/server.go` (L247, L474, L487, L492: route wiring conditionals).
  13. Commits fbd1958e and 3aff7008 (repairs), 7efa313f (DEP-SAMPLES-CLEAN), 7ed4501a and b2a52c1b (runbook and PR template), 2280005c (arb as default).
  14. `docs/reference/mcp-response-changes.md` (449 lines) is held by Area 11 through `release_notes_test.go`.

### Area 3 — Connection, profile, catalog and settings reads redact credentials, and a redacted value never overwrites a stored secret

- **Promise:** Connection, profile, model-catalog, identity-policy and system-settings reads return the canonical REST shape over REST, MCP and arb, with credentials stripped from URLs and secret-looking extras masked (DEP-SECRET-OUTPUT); a client that writes back what it read cannot replace a real secret with the redaction marker.
- **Entry:** `adapter/http/connection_handler.go:ConnectionHandler.Get`/`List`/`Update`, `adapter/http/profile_handler.go`, `adapter/http/model_catalog_handler.go`, `adapter/http/identity_policy_handler.go`, system settings GET/PUT in `adapter/http/server.go` (~L670-690); the MCP tools in `adapter/mcp/tools_connection.go`, `tools_profile.go`, `tools_model_catalog.go`, `tools_model_identity_policy.go`, `tools_system.go` (settings); the dashboard save in `dashboard/src/routes/Settings.tsx`.
- **Sink:** the response JSON projected by `adapter/apimap/connection.go:Connection`, `adapter/apimap/system.go` (`RedactURLCredentials(v.CatalogURL)`), `adapter/apimap/profile.go`, `adapter/apimap/catalog.go`; and the stored values written by `domain/settings/service.go:Service.Update` and `domain/provider/connection_service.go:ConnectionService.UpdatePatch`.
- **Files:**
  1. `adapter/apimap/redact_url.go`, `connection.go`, `profile.go`, `catalog.go`, `identity_policy.go`, `system.go`
  2. `adapter/apidto/connection.go`, `profile.go`, `catalog.go`, `identity.go`, `system.go`
  3. `adapter/http/connection_handler.go`, `profile_handler.go`, `model_catalog_handler.go`, `identity_policy_handler.go`, `server.go`
  4. `adapter/mcp/tools_connection.go`, `tools_connection_models.go`, `tools_profile.go`, `tools_model_catalog.go`, `tools_model_identity_policy.go`, `provider_errors.go`, `tools_system.go`
  5. `domain/settings/service.go`
  6. `adapter/arbcli/commands_admin.go` (connection, profile, catalog, policy and settings rows)
  7. `dashboard/src/routes/Settings.tsx`
  8. Unchanged on the path: `domain/provider/connection_service.go`, `domain/config/teams.go` (`RedactedSecret`)
  9. Tests: `adapter/apimap/redact_url_test.go`, `adapter/apimap/connection_test.go`, `adapter/apimap/system_test.go`, `adapter/http/connection_handler_test.go`, `adapter/http/system_settings_test.go`, `adapter/http/profile_handler_test.go`, `adapter/mcp/tools_system_settings_test.go`, `adapter/mcp/tools_connection_test.go`, `cmd/arbitron/connection_routes_wiring_test.go`, `cmd/arbitron/profile_routes_e2e_test.go`, `cmd/arbitron/model_catalog_routes_e2e_test.go`, `cmd/arbitron/model_settings_wiring_test.go`, `cmd/arbitron/mcp_shapes_providers_test.go`, `dashboard/src/routes/Settings.test.tsx`

- **Folded in:**
  1. `dashboard/src/routes/Settings.tsx` L107 — the save now sends `catalogUrl` only when it differs from the loaded (redacted) value; check the dashboard cannot post the redacted URL back.
  2. `dashboard/src/test-setup.ts` (`asyncUtilTimeout: 10_000`), `dashboard/vitest.config.ts` (30 s test timeout), `dashboard/src/routes/GraphView.test.tsx`, `dashboard/src/graph/arranged/*.test.ts(x)` — test-timing infra only; check no assertion was weakened.
  3. `test/lunaroute` skip of the pi installed-schema test on an unreviewed pi (523d282e) — check the skip condition cannot hide the four baseline failures as passes on a reviewed pi.
  4. `domain/modelcatalog` probe-budget test (62493d52) — test-only.

- **Review 1 — wiring lens:**
  1. `adapter/apimap/connection.go:Connection` — Every connection and settings read on all three transports goes through `apimap` (grep `adapter/mcp/tools_connection.go` and `tools_system.go` for direct domain-struct marshalling that bypasses `apimap.Connection` / `apimap.SystemSettings`).
  2. `cmd/arbitron/main.go:domainStack.httpDeps` — The REST connection routes are registered with the admin-gated services shared with MCP: `cmd/arbitron/main.go` `Connections: ds.connSvc`, `Profiles: ds.profileSvc`, `ModelCatalog = ds.modelRefresh.admin` (no typed-nil); `cmd/arbitron/connection_routes_wiring_test.go`.
  3. `domain/settings/service.go:Service.Update` refuses `RedactedURLMarker` in the catalog URL query or fragment, and `apimap.RedactedURLValue == settings.RedactedURLMarker` is asserted (`adapter/apimap/system_test.go:52`).
  4. `domain/provider/connection_service.go:UpdatePatch` — Check the connection update path for an equivalent guard; G-1 records the missing REDACTED refusal in domain/provider.
  5. `adapter/arbcli/commands_admin.go:adminCommands` — arb admin rows for these tools are bound to the same parity rows (`adapter/apiparity/rows.go` `connection_*`, `profile_*`, `model_*`, `system_settings_*`).

- **Review 2 — failure lens:**
  1. `domain/provider/connection_service.go:UpdatePatch` — Round trip: `GET /connections/{name}` then `PUT` with the returned `extras` and `baseUrl` — the stored secret extras and URL credentials must survive or the PUT must be refused (gap G-1). Same for MCP `connection_update` and `arb connection update --file`.
  2. `adapter/apimap/redact_url.go:RedactURLCredentials` — `RedactURLCredentials` on unparseable, opaque `user:pw@host`, fragment-carried tokens and already-redacted values: never returns the secret, never double-encodes.
  3. `dashboard/src/routes/Settings.tsx:ModelAnnouncementSettings` — Dashboard save with an unchanged redacted catalog URL and a new webhook: only the webhook is sent; the dashboard test goes red if the redacted URL is posted. The dashboard suite has no baseline (gap G-3).
  4. `domain/settings/service.go:Service.Update` — Non-admin caller on any of these routes: refused with the same code on REST and MCP.
  5. `adapter/http/identity_policy_handler.go:Update` — Model-catalog refresh failure and identity-policy oversized or numeric-string input: coded error, nothing persisted (`cmd/arbitron/model_identity_policy_*_wiring_test.go`).

- **Seed evidence:**
  1. `grep -rn 'RedactURLCredentials'` → `adapter/apimap/system.go:17` (catalogUrl), `adapter/apimap/connection.go:18` (baseUrl) and `:32` (URL-valued extras).
  2. `domain/settings/service.go:14` `RedactedURLMarker = "REDACTED"` guarded in `Update` (L75-77); `adapter/apimap/redact_url.go:9` `RedactedURLValue = "REDACTED"`.
  3. `adapter/http/connection_handler.go:226-227` builds the update and calls `UpdatePatch`; `domain/provider/connection_service.go:139` assigns `c.Extras = *extras` wholesale; `grep -n REDACTED domain/provider/connection*.go` finds nothing: no write-back guard.
  4. Mutation survivors `harden:dashboard/src/routes/Settings.tsx` (147 survivors: string literals, L27-L53 load and save branches, L75/L87/L91 `busy && !modelSettings` logic), `harden:dashboard/src/test-setup.ts` (22), and from `harden:other`: `adapter/apimap/profile.go` L64 L71, `adapter/apimap/redact_url.go` L22, `adapter/http/connection_handler.go` L175 L231, `adapter/http/identity_policy_handler.go` L126, `adapter/http/profile_handler.go` L231, `adapter/mcp/provider_errors.go` L28.

### Area 4 — Instance reads and lifecycle controls give one canonical answer over REST, MCP and arb while hiding other users' private runs

- **Promise:** Triggering a run (string and typed inputs), listing, getting, tracing and reading variables and interventions of runs, and pausing, resuming, retrying, rerunning, cancelling, re-prioritising and retrying layout, return the same canonical JSON over REST, MCP and `arb instance …`; another user's private run is not found, a public peer's run is readable but not controllable, and an invalid priority is a 400.
- **Entry:** `adapter/arbcli/commands_instance.go:instanceCommands` rows; `adapter/mcp/tools_instance.go`, `tools_trace.go`, `tools_layout.go` (instance layout retry); `adapter/http/instance_handler.go` routes under `/instances`.
- **Sink:** the response JSON from `adapter/apimap/instance.go` / `instance_layout.go` / `record_window.go`, and the state change in `domain/engine/engine.go` (trigger, pause, resume, retry, rerun, cancel, `SetPriority` via `instance.ValidatePriority`).
- **Files:**
  1. `adapter/apidto/instance.go`, `adapter/apidto/layout.go`, `adapter/apidto/results.go`
  2. `adapter/apimap/instance.go`, `instance_layout.go`, `record_window.go`, `time.go`
  3. `adapter/http/instance_handler.go`, `adapter/http/layout_handler.go`
  4. `domain/engine/instance_list_query.go`, `domain/engine/engine.go`, `domain/instance/priority.go`
  5. `adapter/mcp/tools_instance.go`, `tools_trace.go`, `tools_layout.go`
  6. `adapter/arbcli/commands_instance.go`
  7. `cmd/arbitron/main.go` (`instanceListQuery := engine.NewInstanceListQuery(eng, dismissalRepo, userRepo)`)
  8. Tests: `cmd/arbitron/rest_golden_test.go` with `cmd/arbitron/testdata/rest-golden/instance*.json`, `cmd/arbitron/instance_list_e2e_test.go`, `cmd/arbitron/mcp_shapes_instances_test.go`, `cmd/arbitron/arb_instance_commands_e2e_test.go`, `adapter/http/instance_handler_response_test.go`, `adapter/http/instance_list_query_route_test.go`, `adapter/mcp/tools_instance_test.go`, `tools_instance_codes_test.go`, `tools_instance_parent_test.go`, `tools_instance_submitter_test.go`, `tools_trace_test.go`

- **Folded in:**
  1. `domain/instance/priority.go:ValidatePriority` (8d04a2e9) — invalid priority is 400 on REST, MCP and arb exit 5.
  2. `adapter/apimap/instance.go` submitter identity reveal rule (`revealIdentity`) — check the same rule on all three transports.
  3. The 54 `cmd/arbitron/testdata/rest-golden/instance*.json` fixtures — check they pin the pre-branch REST shape (phase 1 promised no wire change).
  4. Former paired row 3: visibility → classified 404/403 → arb exit is internal to this resource path; `adapter/apimap/classify.go:Classify` and `adapter/arbcli/exitcodes.go:ExitForStatus` are its projections.

- **Review 1 — wiring lens:**
  1. `cmd/arbitron/main.go:domainStack.httpDeps` — `InstanceListQuery` is built once and the same pointer feeds `httpDeps().InstanceList` and `mcpDeps().InstanceList` (`cmd/arbitron/main.go:481`, `:526`); the handler's legacy fallback (`adapter/http/server.go:154` "Nil uses the handler's legacy seams") is unreachable in production.
  2. `adapter/mcp/tools_instance.go:RegisterInstanceTools` — `mcp/tools_instance.go` list returns `unavailable` when `InstanceList` is nil (L158) — prove production never takes it (`cmd/arbitron/list_window_mcp_test.go`).
  3. `adapter/arbcli/commands_instance.go:instanceCommands` — Each lifecycle tool, REST route and arb row is bound by one parity row (`adapter/apiparity/rows.go` `instance_*`, `trace_*`, `variables_*`) and reaches the engine method; `cmd/arbitron/arb_instance_commands_e2e_test.go` drives the real router.
  4. `adapter/http/workflow_handler.go:Trigger` — `instance_trigger` (POST `/workflows/{name}/trigger`): MCP's JSON-string `variables` and REST's object body (parity row note) and arb's `--input` / `--inputs-json` reach the same engine trigger with the same values; `--quiet` prints only the new instance id.
  5. `cmd/arbitron/parity_fixtures_test.go:TestParityFixtures` — MCP results equal REST for every instance row (cases in `cmd/arbitron/mcp_shapes_instances_test.go`), including dismissal-aware listing and the variables of a cancelled run (`instance-variables-cancelled-nil.json`).

- **Review 2 — failure lens:**
  1. `adapter/apimap/classify.go:Classify` — Private peer run: REST 404 (`instance-get-private-peer-404.json`), MCP NOT_FOUND, arb exit 3; public peer pause: 403 / exit 4 (`instance-pause-public-peer-forbidden.json`). Covered in this area’s visibility checks.
  2. `domain/engine/engine.go:Pause` — Lifecycle conflicts (pause a completed run, retry a non-failed run, priority on a completed run): 409 / exit 5 with no state change.
  3. `adapter/http/workflow_handler.go:Trigger` — Bad id, bad filter, bad parent, bad body: 400 before any engine call; empty lists are `[]`, never `null`.
  4. `domain/engine/instance_list_query.go:List` — Limit and offset boundaries (zero, negative, past the end) on `/instances` and MCP `instance_list`: survivors on `adapter/mcp/tools_instance.go` L164-L190 show the window bounds are not pinned.
  5. `domain/engine/engine.go:Cancel` — Concurrent pause and cancel must obey the engine’s allowed transition ordering, with no lost terminal state; do not assume both legal sequential transitions conflict.

- **Seed evidence:**
  1. `grep -rn 'InstanceList[^a-zA-Z]'` → `cmd/arbitron/main.go:481,526`, `adapter/mcp/tools_instance.go:158,189`, `adapter/mcp/deps.go:191`.
  2. `grep -rn 'ValidatePriority('` → only `domain/engine/engine.go:540`: one validation point shared by REST and MCP.
  3. Mutation survivors `harden:adapter/mcp/tools_instance.go` (L164, L168, L175, L182, L185, L190, L224) and from `harden:other`: `domain/engine/instance_list_query.go` L89 L93, `adapter/apimap/instance_layout.go` L40, `adapter/apimap/record_window.go` L24.

### Area 5 — Workflow administration (archive, publish, visibility, transfer, rename, copy, duplicate, delete, audit, groups) is authorised and lands once

- **Promise:** The workflow lifecycle, audit and group routes registered on this branch (2ddbc50e) give REST and `arb workflow …` the same authorised operations MCP has, with canonical results; destructive operations (delete, transfer ownership, visibility change, unpublish) are refused to non-owners and land exactly once.
- **Entry:** `adapter/http/workflow_admin_handler.go` routes; `adapter/mcp/tools_workflow.go` admin tools and `adapter/mcp/tools_workflow_group.go`; `adapter/arbcli/commands_workflow.go` rows and `runWorkflowGroupGet`.
- **Sink:** the workflow service mutation in `domain/workflow/service.go` and the audit record from the audit service, projected by `adapter/apimap/workflow_admin.go`.
- **Files:**
  1. `adapter/http/workflow_admin_handler.go`, `adapter/http/server.go`
  2. `adapter/apimap/workflow_admin.go`, `adapter/apidto/workflow_admin.go`
  3. `adapter/mcp/tools_workflow.go`, `tools_workflow_group.go`, `workflow_errors.go`
  4. `adapter/arbcli/commands_workflow.go`
  5. `domain/workflow/service.go`
  6. `cmd/arbitron/main.go` (`AuditSvc: ds.auditSvc` into `httpDeps`)
  7. Tests: `cmd/arbitron/workflow_admin_routes_e2e_test.go`, `cmd/arbitron/group_authoring_e2e_test.go`, `group_authoring_imports_e2e_test.go`, `group_authoring_paths_e2e_test.go`, `group_authoring_wiring_e2e_test.go`, `group_resolver_scope_e2e_test.go`, `cmd/arbitron/mcp_shapes_workflows_test.go`, `adapter/http/workflow_admin_handler_test.go`, `adapter/mcp/tools_workflow_group_test.go`, `adapter/arbcli/commands_workflow_test.go`
  8. `adapter/http/workflow_handler.go` (publish, visibility, copy, delete and stats entry points)

- **Folded in:**
  1. `adapter/http/workflow_admin_handler.go` L326-L334 — lifecycleErrorMessage branch/message mutations (mutation survivors).
  2. `adapter/apimap/workflow_admin.go` L86 boundary (from `harden:other`).

- **Review 1 — wiring lens:**
  1. `adapter/http/server.go:NewRouterFromDeps` — Every admin route is registered in `adapter/http/server.go` with the same auth middleware as the existing workflow routes, and `AuditSvc` is non-nil in production (`cmd/arbitron/main.go` `httpDeps`).
  2. `adapter/http/workflow_admin_handler.go:Transfer` — Each of `workflow_archive`, `_unarchive`, `_publish`, `_unpublish`, `_set_visibility`, `_transfer_ownership`, `_rename`, `_copy`, `_duplicate`, `_delete`, `_audit`, `_stats`, `_group_*` has a parity row, a REST binding and an arb row, and all three reach the same `workflow.Service` method.
  3. `adapter/arbcli/commands_workflow.go:runWorkflowGroupGet` — `arb workflow group get` (`runWorkflowGroupGet`) is a composite: confirm both bindings it calls are real routes.
  4. `cmd/arbitron/parity_fixtures_test.go:TestParityFixtures` — MCP results equal REST (cases in `cmd/arbitron/mcp_shapes_workflows_test.go`).

- **Review 2 — failure lens:**
  1. `adapter/http/workflow_admin_handler.go:Transfer` — Non-owner delete, transfer, visibility change, unpublish: refused (403 or 404 per the visibility rule) with no mutation; inspect the actual authorization/audit policy for refusals.
  2. `adapter/http/workflow_admin_handler.go:Rename` — Delete of a workflow with running instances, rename onto an existing name, copy into a scope that already has the name: conflict, nothing half-written.
  3. `adapter/http/workflow_admin_handler.go:Transfer` — Retried request (client timeout then retry) on delete or transfer: second call is a clean not-found or conflict, never a second transfer.
  4. `adapter/http/workflow_admin_handler.go:decodeGroupUpsertBody` — Group upsert with an unknown node id or an invalid body; group delete of a missing group: coded 400 or 404.
  5. `adapter/http/workflow_admin_handler.go:Audit` and `adapter/http/workflow_handler.go:Stats` cover invalid windows; L326-L334 survivors belong to lifecycleErrorMessage, not window arithmetic.

- **Seed evidence:**
  1. Commit 2ddbc50e "register workflow lifecycle, audit and group routes"; `adapter/apiparity/rows.go` `workflow_archive` … `workflow_group_*` rows.
  2. Mutation survivors `harden:adapter/http/workflow_admin_handler.go` (L326, L328, L330, L332, L334 ARITHMETIC_BASE), `harden:adapter/mcp/workflow_errors.go` (L136, L148, L150) shared with Area 2.

### Area 6 — Workflow and @lib content CRUD preserves authorization, exact REST scan scope and canonical reads

- **Promise:** Workflow and @lib CRUD returns canonical results across transports. REST exact workflow reads use workflowScope=private/shared for check-refs; ordinary MCP/arb reads retain effective private-then-shared resolution. Library scope=private/shared selects @lib. Canonical manifest reads preserve numeric lexemes while engine loads retain float64, and default dashboard results stay compatible.
- **Entry:** `adapter/arbcli/commands_workflow.go:workflowCommands`; `adapter/mcp/tools_workflow.go` and `tools_library.go`; `adapter/http/workflow_handler.go` and `adapter/http/library_routes.go`; `scripts/arb/install-lib.sh` (PUT `/workflows/@lib/files/arb/<file>?scope=private`).
- **Sink:** the file written or read by `adapter/filesystem/workflow_repo.go` / `file_reader.go` through `domain/workflow/exact_scope.go` (`LoadExact`, `ListFilesExact`, `ReadFileExact`) and `LibraryWrite`/`LibraryDelete`; the canonical read from `domain/layout/workflow_read.go:WorkflowReadService.Read`.
- **Files:**
  1. `domain/workflow/exact_scope.go`, `library_route.go`, `manifest_read.go`, `service.go`
  2. `domain/layout/workflow_read.go`, `domain/layout/query_exact.go`
  3. `adapter/filesystem/file_reader.go`, `workflow_repo.go`, `workflow_operations.go`
  4. `adapter/http/workflow_handler.go`, `library_routes.go`, `result_query.go`, `api_body.go`, `layout_handler.go`
  5. `adapter/apimap/workflow.go`, `workflow_read.go`, `library.go`, `layout.go`; `adapter/apidto/workflow.go`, `workflow_read.go`, `library.go`, `layout.go`
  6. `adapter/mcp/tools_workflow.go`, `tools_library.go`, `tools_layout.go`
  7. `adapter/arbcli/commands_workflow.go`, `adapter/arbcli/testdata/commands-workflow-files-write.golden.json`
  8. `scripts/arb/install-lib.sh`, `tests/arb/install-lib.bats`
  9. `cmd/arbitron/main.go` (`workflowSvc.SetScopedFileReader(fileReader)`, `ds.workflowRead = layout.NewWorkflowReadService(…)`)
  10. Tests: `cmd/arbitron/exact_scope_e2e_test.go`, `workflow_read_e2e_test.go`, `workflow_read_numbers_test.go`, `library_rest_e2e_test.go`, `library_mcp_e2e_test.go`, `install_lib_rest_e2e_test.go`, `mcp_workflow_read_wiring_test.go`, `arb_workflow_commands_e2e_test.go`, `canonical_results_e2e_test.go`, `adapter/http/canonical_results_test.go`, `adapter/http/library_routes_test.go`, `adapter/filesystem/workflow_repo_numbers_test.go`, `adapter/filesystem/file_reader_scoped_test.go`, `domain/workflow/exact_scope_test.go`

- **Folded in:**
  1. Commit 55b5fb71 "keep manifest numbers as float64 for the engine" — `adapter/filesystem/workflow_repo.go`; check a written integer reads back as the engine expects.
  2. `scripts/arb/install-lib.sh` (b5483ad1) — now writes the private `@lib` over REST; check it uses the same route and scope rules (`install_lib_rest_e2e_test.go` against the real server, not only the bats stub).
  3. `adapter/http/result_query.go:canonicalResult` — default (no `?result`) responses keep the legacy shape the dashboard reads (`adapter/apiparity/rest_only.go` legacy rows).

- **Review 1 — wiring lens:**
  1. `adapter/http/workflow_handler.go:SetWorkflowRead` — `SetScopedFileReader(fileReader)` is called at the root (`cmd/arbitron/main.go`), so `ReadFileExact` never returns `ErrScopedReadUnavailable` in production; `SetWorkflowRead(d.WorkflowRead)` (`adapter/http/server.go:244`) gets a non-nil service, so `?result=json` never takes the 503 at `adapter/http/workflow_handler.go:224`.
  2. `adapter/http/result_query.go:parseWorkflowScope` — REST `?workflowScope=` reads call `LoadExact`/`ListFilesExact`/`ReadFileExact` (`workflow_handler.go:230,731,791`); MCP and ordinary arb workflow reads remain effective-scope reads; their scope flag is only for @lib. Exact workflowScope is a REST scanner path.
  3. `domain/workflow/library_route.go:RouteLibrary` — `workflow.RouteLibrary` and `ParseLibraryScope` are the single routing rule on both transports (`adapter/mcp/tools_workflow.go:455,486,520,558`; `adapter/http/library_routes.go:22,46`).
  4. `cmd/arbitron/parity_fixtures_test.go:TestParityFixtures` — MCP results equal REST for create, validate, get, update and file operations (cases in `cmd/arbitron/mcp_shapes_workflows_test.go`; also `canonical_results_e2e_test.go`).

- **Review 2 — failure lens:**
  1. `domain/workflow/exact_scope.go:exactScopeVisible` — A private workflow shadowing a shared one with the same name: `?workflowScope=shared` reads the shared one; another user's private scope is not-found and not read (`TestReadFileExact_OtherUsersPrivateNotFoundAndNotRead`).
  2. `adapter/filesystem/file_reader.go:ReadScopedFile` — Path traversal and library paths through the exact-scope reader (`TestReadFileExact_RejectsLibraryPaths`); `@lib` with `?workflowScope` is refused (`rejectLibraryWorkflowScope`).
  3. `adapter/http/api_body.go:decodeJSONObject` — Write of an invalid manifest, a too-large body, a non-object JSON body (`api_body.go:decodeJSONObject`): 400, nothing written.
  4. `domain/layout/workflow_read.go:WorkflowReadService.Read` — Canonical reads preserve integer/large-number lexemes while engine loads retain float64 (`workflow_read_numbers_test.go`); Read reloads once on SavedRevision mismatch then uses unavailableArrangement, never another revision’s layout.
  5. `scripts/arb/install-lib.sh` — install-lib.sh against a refusing server (401, 404, 500, redirect): stops at the first failure with a non-zero exit, never follows redirects (`--max-redirs 0`).

- **Seed evidence:**
  1. `grep -rn '\.(ReadFileExact|ListFilesExact|LoadExact)('` → `adapter/http/workflow_handler.go:230,731,791`, `domain/layout/query_exact.go:25,43`, `domain/layout/workflow_read.go:65`. MCP ordinary workflow reads intentionally use effective scope; no exact workflowScope flag is exposed there.
  2. `scripts/arb/install-lib.sh:71` `FILES_URL="$BASE_URL/api/v1/workflows/@lib/files"`, `:158-159` the `curl -X PUT …?scope=private` call.
  3. Mutation survivors `harden:domain/workflow/manifest_read.go` (L22, L27, L46, L50), `harden:adapter/arbcli/commands_workflow.go` (L15-L36, the group-get composite), and from `harden:other`: `domain/layout/workflow_read.go` L48 L51 L57, `domain/workflow/exact_scope.go` L73 L75, `domain/workflow/library_route.go` L23, `adapter/http/workflow_handler.go` L194 L209, `adapter/http/library_routes.go` L142, `adapter/http/result_query.go` L80.

### Area 7 — arb uses the selected server with verified TLS and rejects unsupported API versions

- **Promise:** arb selects --server, ARB_SERVER, config, then the local default; trusts system roots plus an optional CA; and presents ARB_TOKEN only to that server. Handshake compares /health apiVersion with MinAPIVersion. Build version is reported for diagnostics, not compared for compatibility.
- **Entry:** `adapter/arbcli/runner.go:RunContext.Connect` (called before the first REST call) and `adapter/arbcli/commands_cli.go:runVersionCommand`.
- **Sink:** the outbound request made by `adapter/restclient/client.go:Client.Do` with the transport from `transportFor`; the refusal from `adapter/arbcli/handshake.go:RunContext.Handshake`; `/health` served by `adapter/http/server.go` (~L315).
- **Files:**
  1. `adapter/arbcli/server.go`, `handshake.go`, `commands_cli.go`, `runner.go`
  2. `adapter/restclient/client.go`
  3. `adapter/buildinfo/buildinfo.go`, `adapter/apidto/health.go`
  4. `adapter/http/server.go`
  5. `cmd/arb/main.go`, `cmd/arbitron/main.go` (`Version: buildinfo.Version` in `httpDeps`), `cmd/arbitron/version.go`
  6. Tests: `adapter/arbcli/server_test.go`, `handshake_test.go`, `commands_cli_test.go`, `adapter/restclient/client_test.go`, `adapter/http/health_version_test.go`, `adapter/buildinfo/buildinfo_test.go`, `cmd/arbitron/health_version_wiring_test.go`, `buildinfo_wiring_test.go`, `arb_version_e2e_test.go`, `version_test.go`, `cmd/arb/main_test.go`

- **Folded in:**
  1. `adapter/arbcli/server.go:DefaultServerURL` — matches the server's default listen address.
  2. `adapter/arbcli/server.go:readCACert` — PEM parse failures name the file.

- **Review 1 — wiring lens:**
  1. `adapter/http/server.go:NewRouterFromDeps` — `/health` reports `d.Version` fed by `buildinfo.Version` at `cmd/arbitron/main.go:528`, not an empty or hardcoded string (`cmd/arbitron/health_version_wiring_test.go`).
  2. `adapter/arbcli/runner.go:RunContext.Call` — `adapter/arbcli/runner.go:RunContext.Connect` only builds the client; RunContext.Call handshakes before the first REST request, and composite_session.go:compositeSession handshakes before composite stream opening.
  3. `adapter/restclient/client.go:transportFor` — `transportFor` builds a pool from the system roots plus the extra CA; there is no `InsecureSkipVerify` anywhere in `adapter/restclient` or `adapter/arbcli`.
  4. `adapter/restclient/websocket.go:newWSDialer` — The token is attached only to requests to the selected base URL (no redirects followed to another host carry it), and the websocket dialer uses the same transport and token (`newWSDialer`).

- **Review 2 — failure lens:**
  1. `adapter/arbcli/server.go:SelectServer` — Precedence: flag beats env beats config beats default; an invalid URL in a higher source is an error, never a silent fall-through (`SelectServer` L75-L77 survivors).
  2. `adapter/arbcli/handshake.go:RunContext.Handshake` rejects malformed health or missing/null/too-old apiVersion; accepts supported API versions independently of absent/dev/older build version text.
  3. `adapter/restclient/client.go:Client.Do` — Unreachable server: exit 6 naming the URL tried; TLS failure with no extra CA: exit 6, never a retry without verification.
  4. `adapter/arbcli/server.go:readCACert` — Unreadable or invalid CA file: usage error before any network call.
  5. `adapter/restclient/client.go:New` — A redirect from the server: not followed to another host with the token (check `Client.Do` and `CheckRedirect`).

- **Seed evidence:**
  1. `grep -rn 'buildinfo.Version'` → `cmd/arb/main.go:45`, `cmd/arbitron/main.go:197,528,1858`; `adapter/http/server.go:315` writes `apidto.Health{Status: "ok", Version: d.Version, APIVersion: apidto.APIVersion}`.
  2. `adapter/arbcli/handshake.go:22` `Handshake`; `adapter/restclient/client.go:179` `Health`, `:222` `transportFor`.
  3. Mutation survivors `harden:adapter/restclient/client.go` (L168, L184, L230), `harden:adapter/arbcli/commands_cli.go` (L83, L92 version outcome), and from `harden:other`: `adapter/arbcli/server.go` L75 L77, `adapter/arbcli/handshake.go` L36.

### Area 8 — System queue, Teams and config administration is admin-gated and changes what queue admission enforces

- **Promise:** `system_update_queue_config`, `system_update_teams_config` and `system_config` are served by one admin-gated `settings.SystemAdmin` shared by REST, MCP and arb; a queue-cap change is swapped into the `QueueCapsStore` that queue admission reads, and raising a cap lets waiting runs start.
- **Entry:** `adapter/http/server.go` PUT `/system/config/queue`, PUT `/system/config/teams`, GET `/system/config`; `adapter/mcp/tools_system.go`; `adapter/arbcli/commands_admin.go` system rows.
- **Sink:** `domain/config/queue_caps.go:QueueCapsStore.Swap` read by `domain/queue/manager.go` admission; `config.SettingsStore` for Teams; the redacted `system_config` projection (`adapter/apimap/system.go`).
- **Files:**
  1. `domain/settings/system_admin.go`
  2. `domain/config/queue_caps.go`, `domain/config/teams_settings.go`
  3. `domain/queue/manager.go`, `domain/queue/positions.go`
  4. `adapter/http/server.go`
  5. `adapter/mcp/tools_system.go`, `adapter/mcp/server.go`, `adapter/mcp/deps.go`, `adapter/mcp/admin_errors.go`
  6. `adapter/apimap/system.go`, `adapter/apidto/system.go`
  7. `adapter/arbcli/commands_admin.go`
  8. `cmd/arbitron/main.go` (`caps := config.NewQueueCapsStore(cfg)`, `queueMgr.SetQueueCapsStore(caps)`, `settingsdomain.NewSystemAdmin(settings, queueMgr, caps)`)
  9. Tests: `cmd/arbitron/system_admin_e2e_test.go`, `cmd/arbitron/mcp_admin_wiring_test.go`, `cmd/arbitron/mcp_shapes_admin_test.go`, `adapter/http/system_admin_routes_test.go`, `adapter/mcp/tools_system_admin_test.go`, `adapter/mcp/tools_system_test.go`, `adapter/apimap/system_admin_test.go`

- **Folded in:**
  1. MCP `system_update_queue_config` numeric-string caps versus REST numbers (parity row note) — check both parse to the same ints and reject the same inputs.
  2. `domain/queue/positions.go` one-line change — check queue positions use the swapped caps.

- **Review 1 — wiring lens:**
  1. `cmd/arbitron/main.go:domainStack.mcpDeps` — One `QueueCapsStore` instance feeds `queueMgr.SetQueueCapsStore`, `NewSystemAdmin` and `mcpDeps().QueueCaps` (`cmd/arbitron/main.go:464,1155`); the MCP fallback that builds a private store (`adapter/mcp/server.go:41-45`) is never taken in production (gap G-2).
  2. `domain/settings/system_admin.go:applyQueueConfig` — `SystemAdmin` is non-nil in both `httpDeps` and `mcpDeps`; each mutating service entry reaches requireAdmin, directly or through applyQueueConfig.
  3. `domain/settings/system_admin.go:PatchQueueConfig` — A cap raise triggers admission of waiting runs (`capRaised`), demonstrated end to end in `cmd/arbitron/system_admin_e2e_test.go`.
  4. `domain/settings/system_admin.go:ReadConfigLocked` — `system_config` reads under `ReadConfigLocked` / `QueueCaps.ReadLocked` and redacts the Teams webhook.

- **Review 2 — failure lens:**
  1. `domain/settings/system_admin.go:applyQueueConfig` — Non-admin caller: 403 on REST, FORBIDDEN on MCP, exit 4 on arb, no swap.
  2. `domain/settings/system_admin.go:applyQueueConfig` accepts each cap only in 1..256 (G-26, owner decision 2026-12-09; 0 is refused); nil pointers preserve fields, and a stored 0 from config.yaml still means unlimited. Do not assume per-user above global is rejected: verify the two-cap policy and coherent Swap/UpdateConfig.
  3. `domain/settings/system_admin.go:capRaised` — `capRaised` boundaries (survivors L138, L140): a stored unlimited (0) cap moved to a limit, equal caps, raise global only, raise per-user only.
  4. `domain/config/queue_caps.go:QueueCapsStore.Swap` — Concurrent queue updates and admission: the swap is atomic against `ReadLocked`; race test.
  5. `domain/settings/system_admin.go:UpdateTeamsConfig` — Teams webhook set to the redaction marker (`config.RedactedSecret`) is refused, not stored.

- **Seed evidence:**
  1. `grep -rn 'SetQueueCapsStore\|QueueCaps\b'` → `cmd/arbitron/main.go:464,1155`, `domain/queue/manager.go:78`, `adapter/mcp/server.go:42-43` (fallback `config.NewQueueCapsStore(deps.Config)`), `adapter/mcp/tools_system.go:247`.
  2. Mutation survivors `harden:domain/settings/system_admin.go` (L70, L106, L138, L140), `harden:adapter/mcp/tools_system.go` (L343, L363, L399, L406).

### Area 9 — Notifications, schedules, users and tokens keep their owner scoping across REST, MCP and arb

- **Promise:** Notification list, unread count, mark-read and dismiss; schedule CRUD and run-now; user list and role change; and token list, create and revoke (MCP and REST only, no arb rows by spec) return canonical shapes, and notification reads fail closed without an identity (8d04a2e9).
- **Entry:** `adapter/http/notification_handler.go`, `schedule_handler.go`, `user_handler.go`, `token_handler.go`; `adapter/mcp/tools_system.go` (notifications), `tools_schedule.go`, `tools_user.go`, `tools_token.go`; `adapter/arbcli/commands_admin.go` rows.
- **Sink:** `adapter/sqlite/notification_repo.go`, `adapter/sqlite/user_repo.go`, the schedule service, and the projections in `adapter/apimap/notification.go`, `schedule.go`, `identity.go`.
- **Files:**
  1. `domain/notification/authz.go`, `domain/notification/ports.go`, `domain/instance/user.go`
  2. `adapter/sqlite/notification_repo.go`, `adapter/sqlite/user_repo.go`
  3. `adapter/http/notification_handler.go`, `schedule_handler.go`, `user_handler.go`, `token_handler.go`
  4. `adapter/apimap/notification.go`, `schedule.go`, `identity.go`; `adapter/apidto/notification.go`, `schedule.go`, `identity.go`
  5. `adapter/mcp/tools_system.go`, `tools_schedule.go`, `tools_user.go`, `tools_token.go`, `admin_errors.go`
  6. `adapter/arbcli/commands_admin.go`
  7. Tests: `adapter/http/notification_handler_test.go`, `user_handler_test.go`, `token_handler_test.go`, `token_canonical_test.go`, `adapter/sqlite/user_repo_test.go`, `adapter/mcp/tools_schedule_test.go`, `tools_schedule_sentinel_test.go`, `tools_user_test.go`, `tools_token_user_codes_test.go`, `cmd/arbitron/mcp_shapes_admin_test.go`

- **Folded in:**
  1. Token rows carry `CLIExclusion: cliExclusionTokenMgmt` in `adapter/apiparity/rows.go` — check no arb command exists for them and the inventory says why.
  2. `schedule_delete` and `token_revoke` canonical bindings (`?result=json`) versus the legacy 204 (`rest_only.go`).

- **Review 1 — wiring lens:**
  1. `domain/notification/authz.go:OwnerScope` — `notification.OwnerScope` is the single scope source for REST (`adapter/http/notification_handler.go:37`) and MCP (`adapter/mcp/tools_system.go:355`).
  2. `adapter/arbcli/commands_admin.go:adminCommands` — Each schedule, user and notification arb row binds to the parity row and reaches the real service (`cmd/arbitron/arb_admin_commands_e2e_test.go`).
  3. `adapter/http/user_handler.go:SetRole` — `user_set_role` reaches `adapter/sqlite/user_repo.go` and is admin-gated on both transports.
  4. `cmd/arbitron/parity_fixtures_test.go:TestParityFixtures` — MCP results equal REST for each row (cases in `cmd/arbitron/mcp_shapes_admin_test.go`).

- **Review 2 — failure lens:**
  1. `domain/notification/authz.go:OwnerScope` restricts absent identity to uuid.Nil, never unrestricted nil; this need not be an HTTP error. Only authenticated admins receive unrestricted scope.
  2. `adapter/http/notification_handler.go:MarkRead` updates the caller’s whole scope; Dismiss targets an id. Neither may mutate another user’s notifications.
  3. `adapter/http/user_handler.go:SetRole` — Demoting the last admin, unknown role, unknown user id: coded refusal.
  4. `adapter/http/schedule_handler.go:RunNow` — Schedule with an invalid cron or a missing workflow; run-now on a disabled schedule.
  5. `adapter/http/token_handler.go:Create` — Token plaintext is returned once on create and never on list (MCP and REST).

- **Seed evidence:**
  1. `grep -rn 'OwnerScope('` → `domain/notification/authz.go:12`, `adapter/mcp/tools_system.go:355`, `adapter/http/notification_handler.go:37`.
  2. From `harden:other`: `adapter/http/notification_handler.go` L79, `adapter/mcp/tools_schedule.go` L213.

### Area 10 — arb instance watch and system watch stream visible events to a documented exit under the shared reconnect policy

- **Promise:** `arb instance watch <id>` (optionally `--subtree`, `--timeout`) prints one JSON event per line until the run finishes — exit 0 on success, 7 on failure or cancel, 8 on timeout, 130 on interrupt — and reports an already-finished run immediately; `arb system watch` streams the caller's visible events until interrupted; a dropped stream gets three reconnects at 1 s, 2 s, 4 s before exit 6. These replace the removed MCP subscribe tools.
- **Entry:** `adapter/arbcli/instance_watch.go:runInstanceWatch`, `adapter/arbcli/system_watch.go:runSystemWatch`.
- **Sink:** stdout event lines from `reconnect.go:writeFrameLine` / `writeArbLine`, and the exit code from `instance_watch.go:runOutcome` / `watchctx.go:stopError`; server side `adapter/http/stream_handler.go` on `/instances/{id}/ws` and `/ws`.
- **Files:**
  1. `adapter/arbcli/instance_watch.go`, `system_watch.go`, `reconnect.go`, `watchctx.go`
  2. `adapter/restclient/websocket.go`
  3. `adapter/http/stream_handler.go`, `adapter/http/system_stream_handler.go`, `adapter/http/server.go`
  4. `cmd/arb/main.go` (signal handling)
  5. Tests: `adapter/arbcli/instance_watch_test.go`, `system_watch_test.go`, `system_watch_context_test.go`, `reconnect_test.go`, `watchctx_test.go`, `adapter/restclient/websocket_test.go`, `adapter/http/stream_credentials_test.go`, `cmd/arbitron/arb_watch_e2e_test.go`, `arb_system_watch_e2e_test.go`

- **Folded in:**
  1. `adapter/arbcli/instance_watch.go:watchReconcileInterval` (5 s) — the periodic re-read that catches a terminal state the stream missed.
  2. `adapter/arbcli/reconnect.go:ReconnectDelays` — must equal the spec's three increasing delays.

- **Review 1 — wiring lens:**
  1. `adapter/restclient/websocket.go:OpenInstanceStream` — `OpenInstanceStream(ctx, id, subtree)` and `OpenSystemStream` dial the routes the server registers (`/instances/{id}/ws`, `/ws` in `adapter/apiparity/rest_only.go`) with the selected transport and token.
  2. `adapter/arbcli/reconnect.go:reconnectStream` — `reconnectStream` is used by both watches (one policy), and each reconnect emits an `arb` line with attempt, max attempts and delay.
  3. `adapter/arbcli/instance_watch.go:instanceWatch.snapshot` — Instance watch reads a snapshot first (`snapshot`) so a finished run exits immediately; the reconcile ticker runs in production, not only in tests.
  4. `adapter/http/system_stream_handler.go:HandleWebSocket` — System watch uses SystemStreamHandler.canSee: authenticated admins see all; non-admins see only owned instances, with unresolved ownership dropped. Do not equate this with every public instance readable by the caller.
  5. `adapter/arbcli/instance_watch.go:runInstanceWatch` — `cmd/arbitron/arb_watch_e2e_test.go` drives a real run to completion through the real router.

- **Review 2 — failure lens:**
  1. `adapter/arbcli/reconnect.go:reconnectStream` — Stream drops and every reconnect fails: exactly three attempts with 1 s, 2 s, 4 s, then exit 6 naming the server (survivor L19).
  2. `adapter/arbcli/reconnect.go:upgradeCLIError` — Upgrade refused with 401, 403 or 404: no reconnect, mapped exit (`upgradeCLIError`, survivors L112-L131).
  3. `adapter/arbcli/instance_watch.go:instanceWatch.run` — Terminal frame missed during a reconnect gap: the reconcile read or the post-reconnect snapshot still ends the watch with the right code.
  4. `adapter/arbcli/watchctx.go:stopError` — `--timeout` expiry exits 8; Ctrl-C exits 130 for instance watch and 0 for system watch (`interruptIsSuccess`).
  5. `adapter/arbcli/instance_watch.go:instanceWatch.rootTerminal` — Subtree watch: a failed child does not end the watch unless the root ends; the root's state decides the exit.
  6. `adapter/http/system_stream_handler.go:canSee` fails closed for missing ownership and requires identity before websocket upgrade; `adapter/arbcli/system_watch.go:runSystemWatch` must forward only these admitted frames.

- **Seed evidence:**
  1. `grep -rn 'ReconnectDelays'` → `adapter/arbcli/reconnect.go:19` `{1s, 2s, 4s}`, used at `:79-:104`.
  2. `adapter/restclient/websocket.go:77` `OpenInstanceStream`, `:86` `OpenSystemStream`, `:63` `newWSDialer(base, transport, token)`.
  3. Mutation survivors `harden:adapter/arbcli/reconnect.go` (L19, L112-L123 upgrade mapping, L131, L196), `harden:adapter/arbcli/instance_watch.go` (L21, L107, L145, L181), and from `harden:other`: `adapter/http/stream_handler.go` L275.

### Area 11 — arb workflow check-refs reads every visible workflow and @lib and reports removed tools and obsolete fields without writing

- **Promise:** `arb workflow check-refs` pages every workflow the caller can see and the `@lib` library, reads their files in their exact scope, and reports references to removed tools and obsolete MCP response fields (compat rules), scoped per DEP-CHECK-REFS-SCOPE; `--dispositions` retires recorded findings; an incomplete scan is an error, never a clean report; it never writes.
- **Entry:** `adapter/arbcli/checkrefs.go:runCheckRefs`.
- **Sink:** the findings report on stdout and the exit code; reads only through `RunContext.Call` on GET bindings.
- **Files:**
  1. `adapter/arbcli/checkrefs.go`, `checkrefs_dispositions.go`
  2. `adapter/apiparity/compat.go`, `compat_rules.json`, `removed_tools.json`
  3. `cmd/arbitron/testdata/frozen-compat-rules.json`, `cmd/arbitron/testdata/frozen-removed-tools.json`
  4. `adapter/arbcli/runner.go` (`Call`, `Emit`)
  5. Read targets on the server: `adapter/http/workflow_handler.go` (list, files), `adapter/http/library_routes.go`
  6. Tests: `adapter/arbcli/checkrefs_test.go`, `checkrefs_scan_test.go`, `checkrefs_scope_test.go`, `checkrefs_safety_test.go`, `checkrefs_dispositions_test.go`, `adapter/apiparity/compat_test.go`, `cmd/arbitron/arb_check_refs_e2e_test.go`, `checkrefs_lib_probe_test.go`, `checkrefs_samples_fixture_test.go`, `parity_conditional_rules_test.go`, `parity_conditional_rename_test.go`
  7. `docs/reference/mcp-response-changes.md`, `adapter/apiparity/release_notes_test.go`, `docs/runbooks/arb-cli-rollout.md`, `.github/pull_request_template.md`, `samples/*/PROFILES.md`, `adapter/arbcli/rollout_docs_test.go`

- **Folded in:**
  1. `adapter/arbcli/checkrefs.go:checkRefsPageSize` (100) — the list page size.
  2. Commit ce73e645 "report unscanned wildcard rules" — check the report names each rule that could not be evaluated.
  3. Seeded item 14 compatibility inventory/release notes: compare every actual MCP changed/removed field with compat_rules.json and removed_tools.json; loading the rules is local; matching independently changed MCP contracts remains paired row 4.
  4. Seeded item 17 samples and rollout: production-rule fixture scans, candidate-only dispositions, complete before/after scans and review of PROFILES repairs for behavioural changes.

- **Review 1 — wiring lens:**
  1. `adapter/arbcli/checkrefs.go:loadCheckRules` — Production rules come from `loadCheckRules` (`apiparity.RemovedTools()` and `CompatibilityRules()` embedded); `checkRefsRuleSource` is only replaced in tests.
  2. `adapter/arbcli/checkrefs.go:checkRefs.get` — Every call `runCheckRefs` makes is a GET binding (grep the bindings it looks up); a test proves no mutating request is sent (`checkrefs_safety_test.go`).
  3. `adapter/arbcli/checkrefs.go:checkRefs.scanWorkflow` — `listWorkflows` pages with explicit limit and offset, and each workflow is read in its exact scope; `scanLibrary` reads both private and shared `@lib`.
  4. `adapter/arbcli/checkrefs.go:runCheckRefs` — The e2e runs against seeded workflows on the real stack and finds a planted removed-tool reference (`cmd/arbitron/arb_check_refs_e2e_test.go`).
  5. `adapter/arbcli/checkrefs.go:loadCheckRules` inventory must cover actual family MCP changes; `adapter/apiparity/release_notes_test.go` ties notes to rules. `cmd/arbitron/checkrefs_samples_fixture_test.go:TestCheckRefsFixture_RepairedSamplesAreClean` and `adapter/arbcli/rollout_docs_test.go:TestRolloutRunbookCoversGate` check the sample/rollout consumers.

- **Review 2 — failure lens:**
  1. `adapter/arbcli/checkrefs.go:checkRefs.listWorkflows` — Server ignores limit or offset (returns a page longer than limit, repeats the first page, duplicates an entry): `incompleteScan`, exit 1 (survivors L432-L434).
  2. `adapter/arbcli/checkrefs.go:checkRefs.get` — One file read fails mid-scan (404, 403, 500): the scan reports incomplete, never a clean result.
  3. `adapter/arbcli/checkrefs_dispositions.go:loadDispositions` — Malformed dispositions fail parsing; an empty array is valid and unmatched keys retire nothing. applyDispositions removes candidate matches only and preserves confirmed findings.
  4. `adapter/arbcli/checkrefs.go:scanUnit` — A reference split across files of one workflow unit (`scanUnit`, `namedIdentifiers`): found once, not missed or doubled.
  5. `adapter/arbcli/checkrefs.go:bareToolName` — Bare tool names versus `mcp__server__tool` forms (`bareToolName`, survivor L139).
  6. `adapter/arbcli/checkrefs_dispositions.go:applyDispositions` retires exact candidate matches only, keeps confirmed findings and counts no unmatched keys; `cmd/arbitron/checkrefs_samples_fixture_test.go:TestCheckRefsFixture_FailedSeedCannotAttestCleanSamples` prevents a failed seed proving clean.

- **Seed evidence:**
  1. `adapter/arbcli/checkrefs.go:78` `checkRefsRuleSource = loadCheckRules`; `:391` `get` issues `rc.Call(ctx, b, params, q, nil)` with a nil body.
  2. `adapter/arbcli/checkrefs.go:410` `listWorkflows` refuses ignored windows; `:495` `scanLibrary`.
  3. Mutation survivors `harden:adapter/arbcli/checkrefs.go` (L37, L139, L304, L396, L432, L434), and from `harden:other`: `adapter/apiparity/compat.go` L109 L112 (rule sort order).

### Area 12 — arb is built, released, installed and verified beside arbitron with matching version stamps

- **Promise:** `arb` ships in the release artifacts, the dev build and the dev deploy for supported macOS and Linux targets; `install.sh` installs and verifies both binaries as a pair; both are stamped with the same `buildinfo.Version`.
- **Entry:** `Makefile` build targets, `.github/workflows/build.yml`, `release.yml`, `installers.yml`, `install.sh`, `deploy/dev/arbdev.sh`.
- **Sink:** the release binary contents and names, the installed `arb` beside `arbitron` under `~/.arbitron`, and `arb version` / `arbitron version` agreeing.
- **Files:**
  1. `Makefile`, `.github/workflows/build.yml`, `.github/workflows/release.yml`, `.github/workflows/installers.yml`
  2. `install.sh`, `deploy/dev/arbdev.sh`
  3. `cmd/arb/main.go`, `adapter/buildinfo/buildinfo.go`, `cmd/arbitron/version.go`
  4. `go.mod`
  5. `adapter/dashboard/dist/index.html`, `adapter/dashboard/dist/assets/main-C8QB2jmS.js` (rebuilt bundle)
  6. Tests: `tests/install/pair.bats`, `shared_pair.bats`, `binary.bats`, `lifecycle.bats`, `e2e.bats`, `security.bats`, `shared_service.bats`, `shared_skeleton.bats`, `tests/release/artifact_name_conformance.bats`, `dist_naming.bats`, `release_workflows.bats`, `tests/deploy/arbdev-pull.bats`, `cmd/arbitron/buildinfo_wiring_test.go`
  7. `docs/install/README.md`, `docs/install/security.md`, `docs/install/upgrading.md`, `tests/release/docs_commands.bats`

- **Folded in:**
  1. `go.mod` changes — check each added dependency is used by `arb` or the server, and none is pulled into `apidto`/`buildinfo` (Area 2 boundary).
  2. The rebuilt `adapter/dashboard/dist` bundle — check it was built from the branch's `dashboard/src` (Settings.tsx change included).
  3. Seeded item 17 install/upgrade guidance: compare documented URLs, binary names, shared/local layouts and failure/rollback claims with install.sh. Former paired row 5 stamp consistency is an installer check; build version is not the handshake gate.

- **Review 1 — wiring lens:**
  1. `Makefile:dist` — The same `-X …/adapter/buildinfo.Version=` ldflag is applied to both binaries in `Makefile` (`BUILDINFO_PKG`) and `.github/workflows/build.yml` (`pkg=…/adapter/buildinfo`) and release.
  2. `install.sh:_fetch_pair_to` — `install.sh` downloads, verifies (checksum) and installs `arb` from the same release as `arbitron`, and refuses a partial pair (`tests/install/pair.bats`).
  3. `deploy/dev/arbdev.sh:do_deploy` — `deploy/dev/arbdev.sh` deploys `arb` with the server (`tests/deploy/arbdev-pull.bats`).
  4. `install.sh:arb_artifact_name` — Artifact names follow the existing convention for both binaries (`tests/release/dist_naming.bats`, `artifact_name_conformance.bats`).

- **Review 2 — failure lens:**
  1. `install.sh:_fetch_pair_to` — Release with a missing `arb` binary for one platform: installer fails clearly, leaves the existing install intact.
  2. `install.sh:verify_download` — Checksum mismatch on `arb` only: install aborts and does not leave a mismatched pair.
  3. `install.sh:download_binary` / install_binary_system place files sequentially: test second-placement failure and exit 2 without promising atomic rollback. run_upgrade / upgrade_shared restart only on successful placement; cover pre-arb installs.
  4. `adapter/arbcli/handshake.go:RunContext.Handshake` — `adapter/buildinfo/buildinfo.go` defaults are display metadata; `adapter/arbcli/handshake.go:RunContext.Handshake` compares apiVersion, so unstamped build text cannot cause incompatibility (former paired row 5).

- **Seed evidence:**
  1. `grep -n buildinfo Makefile .github/workflows/*.yml` → `Makefile:20` `BUILDINFO_PKG := github.com/arbitron/arbitron/adapter/buildinfo`, `.github/workflows/build.yml:46`, `.github/workflows/installers.yml:19,43` (path triggers).
  2. Commits 146a1fe2 (ship arb), bb3cf545 (install and verify), 5cb8dd86 and 8f2169c3 (full gates).
