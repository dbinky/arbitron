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

## Won't Fix

- Windows support, a terminal UI and bespoke shell completion: spec non-goals.
- Login, logout, credential storage and token-management arb commands (`token_*` rows carry `cliExclusionTokenMgmt`): spec non-goal; MCP and REST keep them.
- Full authenticated-deployment and edge-proxy support: spec non-goal; `ARB_TOKEN` is a convenience only.
- CLI coverage for dashboard read-only views, auth flows and inbound webhooks (`adapter/apiparity/rest_only.go`): spec non-goal.
- Pre-existing baseline failures: `test/lunaroute > TestPiModelControlsInstalledSchema` (4) and samples bats 81, 713, 714. Not this branch's job.
- The two Teams webhook stores (`config.SettingsStore` run notifications versus `settings.Service` model-announcement webhook): pre-existing design, not changed by this branch.

## Review evidence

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

## Closed
