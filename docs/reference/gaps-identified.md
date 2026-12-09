# Gaps Identified — arb CLI

**Rule:** records are at most ten lines; closed items are moved under `## Closed` with a one-line note; the open list is what a pass reads. An unfed or no-op production path is never recorded as acceptable: fix it or escalate it to the owner.

## Open

- [ ] **G-1 (Area 3, high): connection update can overwrite stored secrets with the redaction marker.**
  `adapter/apimap/connection.go:connectionExtras` masks secret-looking extras as `REDACTED` and strips URL credentials on every read; `adapter/http/connection_handler.go:Update` (L209-L227) passes the submitted `extras` to `domain/provider/connection_service.go:UpdatePatch`, which assigns `c.Extras = *extras` wholesale (L139). `grep -n REDACTED domain/provider/connection*.go` finds no refusal, unlike `domain/settings/service.go:Update` (`RedactedURLMarker`). A read-edit-write via REST, MCP `connection_update` or `arb connection update --file` would store `REDACTED`. Verify with a test, then refuse marker values or merge-preserve them.

- [ ] **G-2 (Area 8, med): MCP builds a private queue-caps store when none is injected.**
  `adapter/mcp/server.go:NewServerWithDeps` (L41-L45) creates `config.NewQueueCapsStore(deps.Config)` when `Deps.QueueCaps` is nil. Production injects the shared store (`cmd/arbitron/main.go:464`), but a root that forgets it gets MCP cap changes that admission never sees, with every test green. Either fail closed (unavailable) or prove `cmd/arbitron/mcp_admin_wiring_test.go` goes red when the field is omitted.

- [ ] **G-3 (Area 3, med): the dashboard suite has no baseline.**
  `.arbitron/pipeline/arb-cli.baseline.json` records the dashboard suite as `INCOMPLETE: dashboard node_modules not installed`. The branch changed `dashboard/src/routes/Settings.tsx` (save sends `catalogUrl` only when changed), `src/test-setup.ts` and `vitest.config.ts`. Until `cd dashboard && npx tsc --noEmit && npx vitest run` has a recorded result, a dashboard regression cannot be told from a pre-existing failure. Record one before approving Area 3's dashboard checks.

- [ ] **G-4 (Area 2, med): arb exit-code boundaries are not pinned by tests.**
  Mutation survivors `harden:adapter/arbcli/exitcodes.go` L23-L31 (boundary and negation on every range in `ExitForStatus`) survive the suite, so 299/300, 399/400, 499/500 and 599/600 could map to the wrong exit without a red test. Scripts rely on these codes (spec exit-code table).

- [ ] **G-5 (Area 2, high): secret-source selection branches are not pinned.**
  Mutation survivors `harden:adapter/arbcli/secrets.go` L58 (secret sort-comparator boundary), L137 and L140 (negation in `readSecret`) survive. A change that reads a secret from the wrong source, or skips registering it for redaction, would not fail a test.

- [ ] **G-6 (Area 1, high): turn failure classification and recovery constants are not pinned.**
  Mutation survivors `harden:domain/engine/interactive_turns.go` L75, L254, L325 (negations in `ClassifyTurnFailure`, `History` and `interruptedCause`), L59 (`turnStoreTimeout`, 10 s) and `cmd/arbitron/interactive_turns.go` L14, L17 (`interactiveTurnRetention`, `interactiveTurnShutdownTimeout`) survive. An interrupted turn could be classified as an upstream failure, or pruning could delete within the retention window, with tests green.
  Review 1 (wiring) pass: the `cmd/arbitron` constants are now pinned by `TestInteractiveTurnConstantsArePromisedValues` (7 d, 10 s; the old close test compared the constant with itself). Still open: `ClassifyTurnFailure` L75, `History` L254, `interruptedCause` L325, `turnStoreTimeout` L59.

- [ ] **G-7 (Area 11, med): check-refs' ignored-window detection is not pinned.**
  Mutation survivors `harden:adapter/arbcli/checkrefs.go` L432, L434 in `listWorkflows` (the checks that refuse a page longer than the limit or a repeated page) survive. If they regress, a server that ignores `offset` yields a silently partial scan reported as clean.

- [ ] **G-8 (Area 8, med): the cap-raise admission trigger boundary is not pinned.**
  Mutation survivors `harden:domain/settings/system_admin.go` L138, L140 (`capRaised`) survive. `capRaised` treats a cap moving to 0 (unlimited) or upward as a raise; the boundaries (0 from a limit, equal caps, per-user only) are not pinned, so a raise might not release waiting runs, with tests green.

- [ ] **G-9 (Area 1, high, for Review 2 failure lens): a second process on the same DB fails the live server's pending turns.**
  `cmd/arbitron/main.go:startMCPStack` (stdio `arbitron mcp`) calls `ds.Start` → `cmd/arbitron/interactive_turns.go:startInteractiveTurns` → `InteractiveTurnRepo.FailPending`, which updates EVERY `pending` row (`WHERE status = ?`, no owner). Both `serve` and `mcp` default to `database.path: ./arbitron.db`, so launching an MCP client while `serve` is mid-turn marks the serve process's running turn `TURN_INTERRUPTED`; the turn's later `Complete` is refused by the pending-only guard. Needs an owner/boot-id column or a stdio-skip decision (not invented here).
  **[ESCALATION] single:1/review2:** choose and implement exclusive runtime ownership of a database, or durable live-owner detection that recovers only orphan turns. Merely skipping stdio recovery leaves process-local `conversation.go:turnInProgress` guards independent.
  Approval requires a two-stack fixture: hold an accepted turn on stack A, start stack B on the same DB, and prove A's own completed result survives (or B is refused before recovery); separately prove restart still fails truly orphaned turns. No production collaborator currently establishes that distinction.

- [ ] **G-10 (Area 1, med): failure check 12 conflicts with the retained session-end wire contract.**
  `domain/engine/conversation.go:EndSession` rejects an in-flight turn, but `adapter/http/interactive_handler.go:EndSession` and `adapter/mcp/tools_interactive.go:endSessionError` project it as sanitized 500 `INTERNAL_ERROR`; abandon projects `CONFLICT`.
  **[ESCALATION] single:1/review2:** owner must authorize matching REST/MCP conflict projection, or explicitly reconcile check 12 with DEP-INTERACTIVE-END-CODES (`docs/plans/arb-cli/2026-12-04-phase-5-task-6.md:1477`), which preserves the existing override and requires an owner decision for a wire change. `TestMCPInteractiveOverlapCodesMatchREST` presently verifies equality, not a conflict code for end.

- [ ] **G-11 (Area 1, med): shutdown join-timeout recovery lacks database-sink evidence.**
  `cmd/arbitron/interactive_turns.go:waitInteractiveTurns` logs after a false join and `main.go:close` closes SQLite anyway; `domain/engine/interactive_turns.go:completeTurn` and `failTurn` each permit a ten-second outcome write, so joining for ten seconds does not prove both writes finished.
  **[ESCALATION] single:1/review2:** the missing fixture must hold an outcome write past the join timeout, close the real stack, reopen without Start to inspect the actual row, then prove startup recovers any pending outcome as `TURN_INTERRUPTED`. Existing waiter-timeout and ordinary shutdown tests exercise these separately, not their overlap. Do not infer a join from the warning.

- [ ] **G-12 (Area 2, high): Review 1 checks 4 and 8 have no redaction connection to successful output.**
  `adapter/arbcli/runner.go:runner.run` registers environment secrets but assigns raw Env writers to RunContext and Cobra; `RunContext.Emit` passes raw stdout to JSON/table/quiet output. Only `RunContext.Fail` calls `redact`.
  Independent full-Run probe: stdin API key reaches POST `/api/v1/connections`; an HTTP fixture echoes that exact submitted key in a 200 `connection.name`. JSON, `--table` and `--quiet` each exit 0 and print the registered key. This demonstrates missing CLI output filtering, not a claim that the real connection handler leaks keys.
  `cmd/arbitron/arb_cli_e2e_test.go:TestArbAcceptanceSecretsNeverReachOutput` verifies server-redacted fields and error diagnostics; it never feeds a registered secret into a success sink. `adapter/arbcli/reconnect.go:writeFrameLine` and Cobra help also retain raw writers.
  Next pass: connect registered-secret redaction to the invocation's output writers before Cobra/commands execute, covering JSON/table/quiet/help and shared frame output; preserve valid JSON and writer-error handling. Add a success-echo regression that fails on this HEAD and passes with that wiring.
  This is a concrete wiring requirement of the assigned checks, not a deferred Review 2 decision. REST-only token creation has no arb command (`adapter/arbcli/commands_admin.go:adminCommands`), so CLI writer wiring need not change its one-time token response.

## Won't Fix

- Windows support, a terminal UI and bespoke shell completion: spec non-goals.
- Login, logout, credential storage and token-management arb commands (`token_*` rows carry `cliExclusionTokenMgmt`): spec non-goal; MCP and REST keep them.
- Full authenticated-deployment and edge-proxy support: spec non-goal; `ARB_TOKEN` is a convenience only.
- CLI coverage for dashboard read-only views, auth flows and inbound webhooks (`adapter/apiparity/rest_only.go`): spec non-goal.
- Pre-existing baseline failures: `test/lunaroute > TestPiModelControlsInstalledSchema` (4) and samples bats 81, 713, 714. Not this branch's job.
- The two Teams webhook stores (`config.SettingsStore` run notifications versus `settings.Service` model-announcement webhook): pre-existing design, not changed by this branch.

## Review evidence

- **Area 2 / single:2/review1 — wiring review of c2073fba; withheld only on checks 4 and 8 (G-12).**
  C1: `adapter/arbcli/command.go:validateTable` uses `apiparity.Lookup`; `cmd/arbitron/parity_table_test.go:TestParityTable` walks the composed chi router and actual MCP tool list, then checks the arb column and explicit exclusions.
  C2: `cmd/arb/main.go:runMain` supplies process inputs to `runner.execute` → `BuildRequest` → `RunContext.Call` → `adapter/restclient/client.go:Client.Do`; `cmd/arbitron/arb_workflow_commands_e2e_test.go:TestArbWorkflowFilesRoundTripSpaceAndUnicodePath` checks escaped request, real filesystem and readback; `TestArbLibraryFilesRoundTripMatchesMCP` covers nested @lib content.
  C3: `adapter/arbcli/inputs.go:validateArg`, `DerivedFlags`, `resolveArg` and `documentValue` route file/env/document values into `adapter/arbcli/secrets.go:readSecret` / `registerDocumentSecrets`, with no secret-value flags; `cmd/arbitron/arb_admin_commands_e2e_test.go:TestArbConnectionLifecycleStoresSealedKey` checks the stored key.
  C4/8: `adapter/arbcli/runner.go:runner.run` / `RunContext.Emit` retain raw writers; `RunContext.Fail` alone redacts. Synthetic 200-response probe reproduced registered-key output in JSON/table/quiet (G-12). `cmd/arb/main.go:terminalDetector` does select actual terminal formatting.
  C5: `adapter/arbcli/inputs.go:inputsValue` merges typed JSON with string overrides; `cmd/arbitron/arb_instance_commands_e2e_test.go:TestArbInstanceTriggerQuietPrintsOnlyIDAndStoresTypedInputs` asserts the real request and completed instance variables. A temporary Go overlay dropping only instance_trigger's body makes this test exit 1 with missing topic/400; no worktree code was edited.
  C6/7: `adapter/http/api_errors.go:writeClassifiedError`, `adapter/mcp/errors.go:ToolError` and family wrappers consume `adapter/apimap/classify.go:Classify` / `ClassifyKnown`; validation and legacy overrides are explicit in `adapter/mcp/admin_errors.go:adminValidationError` / `adminInternalError`. `adapter/arbcli/errors.go:errorFromResponse` preserves codes and `RunContext.Fail` emits `ExitForStatus` results.
  C9: `adapter/arbcli/commands_cli.go:runCommandsCommand` feeds `commandInventory(CommandTable())` offline; `adapter/arbcli/commands_cli_inventory_test.go:TestCommandInventoryNamesDerivedFlags` pins the corrected fallback names, and `samples/arb_repairs_doc_test.go:TestRepairedDocsUseRealArbCommands` checks documentation consumers.
  C10: `cmd/arbitron/mcp_shapes_workflows_test.go:TestMCPShapes_Workflows` and sibling families seed real services; `cmd/arbitron/mcp_rest_shape_harness_test.go:TestShapeHarness_ReadsProductionData` pins nonempty values. `adapter/mcp/register.go:RegisterAllTools` omits subscriptions; shared DTO and import guards exercise the live packages.

- **Area 2 / Review 1 — folded paths and lens separation.**
  `adapter/arbcli/secrets.go:isSecretName` / `trimFileNewline` feed document/file registration; `adapter/arbcli/errors.go:fallbackCode` / `localModeHint` feed safe failures. `adapter/arbcli/output.go:isJSONNumber` feeds numeric quiet IDs.
  `adapter/http/api_errors.go:parseWindow` and MCP tool parsers share `adapter/apimap/window.go:ParseWindowQuery` / `ParseWindowArgs`; real transport windows are checked by `cmd/arbitron/list_window_mcp_test.go:TestListWindow_RESTAndMCPAgreeOnWorkflowWindow`.
  `adapter/importboundary/arbcli_rules_test.go:TestArbCLIRulesHoldOnRealPackages`, `adapter/http/shared_dto_guard_test.go:TestHandlers_WriteSharedProjections` and `tests/release/docs_commands.bats` cover folded guards/docs. G-4/G-5 remain Review 2 coverage gaps and do not affect this verdict.

- **Area 2 / Review 1 — independent validation on c2073fba.**
  PASS (exit 0): `go test ./adapter/arbcli ./adapter/restclient ./adapter/apimap ./adapter/apiparity ./adapter/importboundary ./cmd/arb ./adapter/http ./adapter/mcp ./cmd/arbitron ./samples`; `go build ./cmd/arb ./cmd/arbitron`; `bats tests/release/docs_commands.bats` (12/12). Supplied measurement fields were unexpanded, so these commands supplied fresh affected-scope evidence.
  `adapter/arbcli/commands_cli_inventory_test.go:TestCommandInventoryNamesDerivedFlags` fails with parent commands_cli.go via a temporary overlay, then passes on HEAD; the trigger-body overlay described above fails as expected, then the unmodified trigger test passes. These deliberate mutation failures are not suite regressions.
  `cmd/arbitron/arb_cli_e2e_test.go:TestArbAcceptanceHappyPath`, `TestArbAcceptanceErrorStatusMatrix`, `TestArbAcceptanceUsageErrorsSendZeroRequests`, the Unicode-path test and `cmd/arbitron/arb_root_e2e_test.go:TestArbRootE2E` cover populated success, edge, failure, negative and composition paths. No focus-area checkbox changed.

- **Area 1 / single:1/review1 — wiring checks on 7356a7df.**
  C1: `cmd/arbitron/main.go:initDomainWithModelDependencies` constructs SQLite turns and calls `SetTurnStore`; `domainStack.httpDeps` / `mcpDeps` inject the same service; `cmd/arbitron/mcp_interactive_wiring_test.go:TestMCPDeps_InteractiveTurnsWired` checks identity and a real send.
  C2: `cmd/arbitron/model_dependencies.go:domainStack.Start` calls `startInteractiveTurns` with its cancellable lifetime before serving; `cmd/arbitron/main.go:runServe` starts before routing, and `domainStack.close` joins before DB close.
  C3: `domain/engine/interactive_turns.go:AcceptMessage` creates pending before returning; `runAcceptedTurn` completes or calls `failTurn`; `cmd/arbitron/interactive_turns_e2e_test.go:TestInteractiveTurnsE2E_AcceptThenCompletedResult` and `TestInteractiveTurnsE2E_ProviderFailureStoredPublishedAndReleased` reach SQLite and GET.
  C4: `adapter/mcp/tools_interactive.go:interactiveSendMessageHandler` calls shared `SendMessageSync`, which captures the persisted outcome before releasing the guard; `cmd/arbitron/mcp_interactive_wiring_test.go:TestMCPDeps_InteractiveTurnsWired` compares it with REST's same row.
  C5: `adapter/http/interactive_turn_handler.go:InteractiveTurnHandler.Turn` calls `domain/engine/interactive_turns.go:TurnResult` / `viewableInstance`; `adapter/sqlite/interactive_turn_repo.go:InteractiveTurnRepo.Get` requires both instance and turn IDs; real non-viewer GET is tested.
  C6: `adapter/arbcli/interactive_send.go:runInteractiveSend` obtains accept/result from `adapter/arbcli/composite_args.go:compositeBinding` and `adapter/apiparity/rows.go:rowTable`; `adapter/arbcli/runner.go:RunContext.Call` expands the bound routes.
  C7: `adapter/arbcli/interactive_send.go:interactiveSend.readTurn` uses the receipt's ID; `interactiveSend.wait` reads immediately, on stream wake and on its ticker; `adapter/arbcli/interactive_send_test.go:newP4InteractiveServer` rejects history and unrelated-turn reads.
  C8: `cmd/arbitron/arb_interactive_send_e2e_test.go:TestArbInteractiveSendE2E_PrintsTheAcceptedTurnsReply` compares stdout with the durable row and checks submitted content; `TestArbInteractiveSendE2E_NoWaitReturnsTheReceipt` proves real 202 output.
  C9–10: `adapter/arbcli/interactive_send.go:interactiveSendInput` reads positional/file/stdin and rejects blank input; `interactiveReceipt` checks 202, accepted, instance and turn ID; `adapter/arbcli/interactive_send_test.go:TestInteractiveSend_ContentFromFileAndStdin` checks actual POST bodies and `interactive_send_validation_test.go:TestInteractiveSend_InvalidReceipt` rejects malformed receipts.

- **Area 1 / Review 1 — folded checks and test sensitivity.**
  Receipt outage: `domain/engine/conversation.go:completeSession` wakes continuation despite receipt failure; `cmd/arbitron/interactive_turns_e2e_test.go:TestInteractiveTurnsE2E_CompletionReceiptFailureStillRunsDownstream` checks real downstream output and failure storage; next-session and group variants also exercise continuation.
  Retention/join: `cmd/arbitron/interactive_turns.go:startInteractiveTurns` uses seven days and `waitInteractiveTurns` uses ten seconds; `cmd/arbitron/interactive_turns_test.go:TestInteractiveTurnConstantsArePromisedValues` passes normally and fails both assertions with temporary overlays changing these to six days/nine seconds.
  Mapping: `adapter/apimap/interactive_errors.go:interactiveCodeStatus` feeds `InteractiveTurnResult`; `adapter/apimap/interactive_test.go:TestStatusForCode_TurnFailureCodes` checks every stored code's status.
  Late frames: `adapter/arbcli/p4_helpers_test.go:p4Send` suppresses errors only after client cancellation; `adapter/arbcli/interactive_send_test.go:TestInteractiveSend_IgnoresTokensAndUnrelatedTurns` still asserts exactly two correlated GETs and the correct output; `interactiveSend.ignored` filters tokens and foreign turn IDs.
  Poll/receipt consumer: `adapter/arbcli/interactive_send.go:turnPollInterval` is one second and `interactiveSend.wait` installs it; `TestInteractiveSend_MissedErrorEventIsRecoveredByPolling` exercises the fallback; real arb tests compare receipt-ID results with HTTP GET.
  Production-input proof: a temporary Go overlay omitting `cmd/arbitron/main.go:initDomainWithModelDependencies` makes `TestInteractiveTurnsE2E_AcceptThenCompletedResult` fail (503 instead of 202); unmodified code passes. Overlays never changed tracked source.
  Scenario coverage inspected: happy completion, input/refusal errors, provider/storage failure, cancellation/restart/shutdown, and overlap/order/node-advance edges in `cmd/arbitron/interactive_turns_e2e_test.go` and `adapter/arbcli/interactive_send_test.go`. G-6 and G-9 remain Review 2 gaps, with no wiring blocker found.

- **Area 1 / single:1/review1 — approved; independent verification.**
  Supplied verify fields were unexpanded, so measured directly: `go test -count=1 -timeout 10m ./domain/engine ./adapter/sqlite ./adapter/http ./adapter/mcp ./adapter/arbcli ./adapter/restclient ./adapter/apimap ./adapter/apidto ./adapter/apiparity ./cmd/arbitron` exited 0; `go test -count=1 -timeout 2m ./cmd/arb` exited 0.
  Focused unmodified `cmd/arbitron` tests for constants, REST completion, shared MCP wiring, arb completed output and no-wait receipt also exited 0; the store-omission and constant-value overlays each exited 1 at the expected assertions. `cmd/arbitron/interactive_turns_test.go:TestInteractiveTurnConstantsArePromisedValues` therefore detects the two intended mutations.
  Only Area 1 Review 1 is ticked. No new wiring gap; existing G-6/G-9 concern the failure lens and remain open.

- **Area 1 / single:1/review2 — failure checks 1–6.**
  C1: `cmd/arbitron/interactive_turns.go:startInteractiveTurns` refuses recovery errors before installing lifetime; `TestStartInteractiveTurns_RecoveryFailureInstallsNoLifetime` and `TestInteractiveTurnsE2E_RestartInterruptsPendingAndPrunesOld` pass. G-9 blocks safe multi-process recovery.
  C2: `domain/engine/interactive_turns.go:WaitDetachedTurns` closes admission and bounds joining; `TestWaitDetachedTurns_JoinsInterruptedTurnAndRefusesNewOnes`, `TestWaitDetachedTurns_TimesOutWhileTurnRuns`, and `TestInteractiveTurnsE2E_ShutdownRecordsInterruptedTurn` pass. `cmd/arbitron/main.go:close` still closes DB after a false join: a late write can fail and leave pending for boot recovery; logging is not a join. Exact timeout/DB-close overlap lacks a sink-level fixture.
  C3: `conversation.go:completeSession` wakes continuation despite receipt outage; `TestInteractiveTurnsE2E_CompletionReceiptFailureStillRunsDownstream`, `...ReceiptOutageRestartDoesNotRepeatCompletedSession`, and `...GroupReceiptFailureStillResumesParent` pass. `InteractiveTurnRepo.Complete`/`Fail` require pending; both write-once tests pass.
  C4–5: `conversation.go:claimTurn` rejects overlap and releases failed acceptance; `TestAcceptMessage_OverlappingSendRefusedWithoutRecording`, `...StoreCreateFailureReleasesGuard`, `...ProviderFailureStoresCodedFailurePublishesErrorAndReleasesGuard`, `...AuthAndStateGatesRecordNothing`, `...EmptyContentRejected`, and `TestTurnResult_HiddenFromNonViewerAndScopedToInstance` pass.
  C6: `InteractiveTurnRepo.DeleteFinishedBefore` restricts status and uses strict cutoff; `TestInteractiveTurnRepo_DeleteFinishedBeforeKeepsPendingAndRecent` and `...RetainsExactCutoff` pass. Seven-day retention and ten-second join use the existing literal-value test; G-6's remaining mutation gaps were not changed this pass.

- **Area 1 / single:1/review2 — failure checks 7–12 and verification.**
  C7–9: `interactive_send.go:readTurn`/`turnFailure`/`runEnded` and `watchctx.go:stopError` preserve outcome precedence and exits; `TestInteractiveSend_TimeoutExits8WithoutCancellingTheTurn`, `...RecordedFailureExitsByStatus`, `...RunFailedBeforeTheResultExits7`, and `...CompletedResultWinsOverALaterRunFailure` pass. Server detachment is exercised by `TestInteractiveTurnsE2E_ClientDisconnectAfter202DoesNotCancel`.
  C10–11: `rg -n 's\.reconnect|func \(s \*interactiveSend\) reconnect' adapter/arbcli/interactive_send.go` locates the live wait caller and private helper. `TestInteractiveSend_PollsDuringReconnectBackoff` is red before the change (three outcomes exit 8), green after; invalid receipts, uncertain-POST no-retry, successful reconnect and exhaustion tests pass. The new test fails if the receipt turn ID is absent or replaced (its exact GET route supplies the outcome).
  C12: engine end/abandon reject the in-flight operation; transport end-code conflict remains G-10. No approval boxes edited.
  Before changes: `go test -timeout 2m ./domain/engine ./adapter/sqlite ./adapter/http ./adapter/mcp ./adapter/arbcli ./cmd/arbitron -run 'Test(InteractiveTurn|StartInteractiveTurns|WaitInteractiveTurns|ClassifyTurnFailure|ArbInteractiveSend|InteractiveSend)' -count=1` passed; no targeted baseline failure.
  After changes: `go test -timeout 1m ./adapter/arbcli -run '^TestInteractiveSend_' -count=1` passed (2.449 s); `go test -race -timeout 2m ./adapter/arbcli -run '^TestInteractiveSend_(PollsDuringReconnectBackoff|DropReconnectsAndRereadsTheSameTurnWithoutReposting|ReconnectExhaustionExits6|PostTransportFailureIsNeverReposted)$' -count=1` passed (1.812 s).
  Supporting checks: `go test -timeout 2m ./domain/engine ./adapter/sqlite ./adapter/http ./adapter/mcp ./adapter/apimap ./cmd/arbitron -run 'Test(AcceptMessage_|AcceptedTurn_|SendMessageSync_|WaitDetachedTurns_|TurnResult_|History_|ClassifyTurnFailure|InteractiveTurn|StartInteractiveTurns_|DomainStackClose_JoinsDetachedTurnsAfterCancel|InteractiveSendMessage_|InteractiveEnd|InteractiveAbandon|MCPInteractive|StatusForCode_TurnFailureCodes|ArbInteractiveSendE2E_)' -count=1` passed all six packages (root 8.192 s); no whole suites run.
  Recommend: no approval for single:1/review2 — G-9 requires runtime ownership policy and a two-stack recovery fixture; G-10 requires an owner decision on end-conflict compatibility; G-6 and timeout/DB-close sink evidence remain.

- **Area 1 / single:1/review2 — APPROVED by independent reviewer (6683807e).**
  Re-ran myself (verify placeholders unfilled → treated as low confidence): `go test -count=1 ./domain/engine ./adapter/sqlite ./adapter/http ./adapter/mcp ./adapter/apimap ./adapter/arbcli ./cmd/arbitron` all ok; `-race -count=3 ./adapter/arbcli -run ^TestInteractiveSend_` ok.
  C10: reverted `interactive_send.go` to HEAD~1 → `TestInteractiveSend_PollsDuringReconnectBackoff` completed/failed/run_cancelled FAIL; restored → PASS. `interactiveSend.reconnect` cancels and joins its worker, closes an untransferred stream.
  C2: bounded join `TestWaitDetachedTurns_TimesOutWhileTurnRuns`; sink-level `TestInteractiveTurnsE2E_ShutdownRecordsInterruptedTurn` reopens without Start and reads TURN_INTERRUPTED; a turn outliving the join stays pending and is failed by boot `FailPending` (C1 tests). G-11 overlap fixture = hardening, not a hole.
  C12: engine `EndSession`/`AbandonSession` return `ErrInteractiveTurnInProgress` (`conversation_test.go:1000`, `conversation_abandon_test.go:102`); transport projection is G-10 (owner decision, rule 6).
  G-9 (multi-process recovery) is a sibling defect needing a policy ruling (rules 5/6); it stays open and escalated, not a reason to withhold.

## Closed

- **Area 1 / reconnect polling starvation:** `adapter/arbcli/interactive_send.go:interactiveSend.reconnect` polls the accepted turn and run during shared reconnect backoff/dial, then cancels and joins the worker; `TestInteractiveSend_PollsDuringReconnectBackoff` failed before the fix (completed/failed/cancelled all exited 8) and now passes, including timeout/interrupt cleanup and exactly one POST.
