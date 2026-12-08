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

## Closed
