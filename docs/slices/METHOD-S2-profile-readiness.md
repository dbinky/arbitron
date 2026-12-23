---
slice: METHOD-S2-profile-readiness
title: Report profile readiness and refuse one-family ARB starts
depends_on: [METHOD-S1-default-profiles]
root_test: cmd/arbitron:TestProfileReadiness_Root
entry_point: initDomainWithModelDependencies
scope_paths:
  - docs/slices/METHOD-S2-profile-readiness.md
  - docs/install/README.md
  - cmd/arbitron/
  - domain/provider/arb_family_snapshot.go
  - domain/workflow/resolve.go
  - domain/workflow/validation.go
  - domain/workflow/validation_group.go
  - domain/workflow/workflow.go
  - adapter/provider/cache.go
  - adapter/provider/model_snapshot.go
  - adapter/provider/model_snapshot_test.go
  - adapter/provider/profile_readiness.go
  - adapter/sqlite/profile_seed.go
  - adapter/apimap/classify_phase2.go
  - adapter/apimap/classify_schedule.go
  - adapter/http/server.go
  - adapter/http/workflow_handler.go
  - adapter/http/instance_handler.go
  - adapter/mcp/deps.go
  - adapter/mcp/tools_instance.go
  - adapter/mcp/tools_workflow.go
produces: [NewARBFamilySnapshotter, ErrSecondModelFamilyRequired, ResolvedName, RunnableModelFamilies, ReadPendingProfileDefinitions, NewProfileReadinessReader, ProfileReadinessReader, ValidateWithProfileReadiness]
consumes: [provider.BundledDefaults, sqlite.ProfileRepo, provider.ModelSnapshotter, workflow.LoadVisibleFiltered, modelidentity.ClassifyFamily, provider.ValidatePinRoutes, provider.ExecutionGate, workflow.ModelConsumers, apimap.ValidationResult, initDomainWithModelDependencies]
---

# METHOD-S2-profile-readiness

This slice delivers the reporting part of method step 3 (§4.5 and §9 in
`docs/ideas/arbitron-method.md`). It implements decisions 0069, 0071 and 0161
for validation and 0086, 0162 and 0163 for starting runs. It supplies the
start refusal and tests required by METHOD-S4's merge gate. Build it after
METHOD-S1 lands. That slice owns the default list, `BundledDefaults` and
the per-alias seed records.

Scope is R3 (`wire-contracts`, the MCP tools). Dashboard presentation,
sample alias changes (METHOD-S3), second-family judge defaults,
the `adopt` skill (METHOD-P8), and `samples/` are outside this slice.

## Contract

- On an install whose runnable profiles span exactly one known model family,
  refuse a new run of any workflow whose name starts with the literal
  `ARB-`. The refusal carries 0086's message,
  `needs a judge from a second family; add a connection for one`.
  REST returns 409 `CONFLICT`, MCP returns `CONFLICT`, and `arb` exits 5.
  The check applies across private and shared scopes, including an adopter's
  own workflow and a private copy that keeps its name. A copy renamed away
  from the prefix and the ordinary stage pipelines can still start on one
  family. Two runnable families clear this check. Use the install's profiles
  even for `ARB-baseline` and `ARB-gate-smoke`, which name no model profile.
  A refused start creates no instance and enqueues no work.
- Count families of stored profiles that resolve on their configured routes
  through the live registry, connection metadata and existing pin and route
  checks. Count the vendor of the resolved model using
  `modelidentity.ClassifyFamily` with its route provider. Its prefix and alias
  rules apply, including the exclusion of unresolved identity and the
  LunaRoute Claude-shaped aliases. A catalog entry, a pending seed, a
  connection by itself, or a profile whose connection is missing supplies no
  runnable family. A route that cannot be resolved supplies none either.
  Read this state at start, under the existing model-pin read lease.
- Workflow validation retains its existing results and node attribution.
  A pending default whose family cannot resolve gets `PROFILE_NOT_RUNNABLE`
  in `errors` and makes `valid` false. Say that profile `<alias>` is defined
  but not runnable, that no model of `<family>` could be resolved, and to
  sign in to that vendor or add a connection for it. A confirmed missing
  named connection retains `UNKNOWN_CONNECTION` with the instruction
  `profile <alias> needs a connection named <connection>`. Report the
  effective definition, including an admin's stored override or a config
  override in the journal. An alias with neither a stored definition nor a
  pending definition is unknown. In particular, the bundled list and an
  offered record alone cannot make a deleted default defined again. Preserve
  the existing kind, file and structural findings. Report readiness from
  the results of existing resolution and seed processing, with zero added
  probes, login checks, credential reads or catalog fetches in either request.

## Task 1 — Refuse starts before an instance exists

- [x] Add `cmd/arbitron:TestProfileReadiness_Root` in
  `cmd/arbitron/profile_readiness_test.go`, with a `one_family_start` subtest.
  Call `initDomainWithModelDependencies` directly in the root test body and
  call `Start`. Use the METHOD-S1 fresh-config and catalog fixtures, with
  controlled transport and runner leaves, and wait for the bundled Anthropic
  profiles to resolve. Use `NewRouterFromDeps(ds.httpDeps())` and
  `newMCPServer(ds)` and dispatch actual registered routes and tools. Use
  temporary database and workflow roots with sample seeding disabled. Give
  the two profile-free test workflows the names `ARB-baseline` (shared and
  visible to the caller) and `ARB-gate-smoke` (private). Use harmless transforms
  so the pre-change failure is an actual accepted start. Assert REST
  `POST /api/v1/workflows/{name}/trigger` and MCP `instance_trigger` both
  refuse both names with the exact code and message from the contract and
  leave no instance row or queue entry. Use the real `arb` binary built as in
  `arb_root_e2e_test.go` against the same in-process HTTP router. Assert exit
  5, empty stdout and the existing JSON error on stderr with the same code,
  message and HTTP status. Test `NOT_FOUND` for an invisible shared ARB name
  with a caller lacking access, to protect the existing visibility boundary.
  A legacy folder addressed by an `ARB-` name with a different embedded
  manifest label is refused too.
  A private copy under a different name and a non-ARB stage workflow that uses
  a resolved bundled profile start successfully. Add a live profile on a
  provider-prefixed Anthropic model and confirm the install still has one
  family. An unreferenced second-vendor profile with a missing connection
  also leaves both names refused. Make that profile resolve on a real test
  connection through the existing services and confirm both names now start
  without a server restart, with persisted instances. Use runtime-generated
  test key material only where the existing storage setup requires it. Run
  the root subtest alone and verify the one-family assertions fail before
  changing production code.
- [x] Add a case to `adapter/provider/model_snapshot_test.go` for family
  enumeration using real profiles, metadata and the existing route and
  version checks. Assert that a second spelling of the same vendor contributes
  one family, a working profile for another vendor contributes a second, and
  a missing connection, an unresolvable route and a LunaRoute Claude-shaped
  alias contribute none. Include a LunaRoute alias alongside a known
  non-Anthropic family so incorrectly counting the alias as Anthropic makes
  the test fail. Verify red before production edits.
- [x] In `adapter/provider`, give the existing `ModelSnapshotter` a
  `RunnableModelFamilies` reader over one cloned live `ProfileCache`
  generation. Reuse the snapshotter's local connection and pin-resolution
  logic and the route inventory's base profile path (`VersionRequestsForWorkflow`
  with no consumers). Classify the model and route that pass that check,
  including the existing handling of native opaque pins. Skip known
  unrunnable bindings and unknown vendors. Return unexpected store and
  cancellation errors through the existing error path, without interpreting
  them as a one-family result. Leave regular per-workflow pin capture and its
  requested aliases intact.
- [x] In `domain/provider`, wrap `ModelSnapshotter` with
  `NewARBFamilySnapshotter`. The wrapper consults the family reader for the
  resolved workflow's `ARB-` name before delegating pin capture and returns
  `ErrSecondModelFamilyRequired` with 0086's message when the set size is
  exactly one. Have `LoadVisibleFiltered` carry the authorized lookup name
  on a copy of the returned workflow as in-memory metadata, exposed by
  `ResolvedName`. Preserve the manifest's `Name`, which can differ in a
  legacy folder. In `initDomainWithModelDependencies`, wrap the real snapshotter at the existing
  `SetModelSnapshotter` call. `Engine.trigger` already invokes it after the
  visibility check and before creating or enqueuing any instance, including
  when the alias list is empty. Keep this on the same lease as pin capture.
- [x] Classify the wrapped sentinel as the existing conflict in `apimap`.
  Route that sentinel through the classification in REST `WorkflowHandler.Trigger`
  and MCP `triggerToolError`, using the sentinel's message without the internal
  pin-capture wrapper text. Retain the existing error handling for other
  failures and the current `arb` exit mapping. Run the focused adapter and
  `one_family_start` tests and verify green.

## Task 2 — Carry the refusal through other new-run routes

- [ ] Extend `cmd/arbitron:TestProfileReadiness_Root` with `rerun_and_run_now`.
  On one family, rerun a terminal `ARB-` instance and fire an enabled schedule
  for a visible `ARB-` workflow through their existing REST and MCP entry
  points. Use an otherwise eligible prior run and schedule so the attempt
  reaches `Engine.trigger`. Assert 409 `CONFLICT` and MCP `CONFLICT`, 0086's
  message and no new run or queue entry for either. Run the subtest and
  confirm the current operation-local error mapping fails these checks.
- [ ] Include the sentinel in the existing REST rerun and shared run-now
  classifiers. MCP rerun uses `ToolError` and schedule run-now already shares
  `ClassifySchedule`. Keep the guard on the common trigger path for spawned
  workflows, workflow-kind group tasks, reruns and scheduled starts. This
  leaves resume and retry of an existing run on their current paths. Verify
  the subtest passes.

## Task 3 — Report the definition and the next action in validation

- [ ] Extend `cmd/arbitron:TestProfileReadiness_Root` with `validation`. Boot
  through the same entry point on a fresh database while the catalog transport
  cannot resolve the bundled tiers. Verify a default named by the fixture
  workflow exists in the seed journal and has no stored profile. Drive the
  actual REST `POST /api/v1/workflows/{name}/validate` route and MCP
  `workflow_validate`. Assert the same `valid` and `errors` payload on both,
  with `PROFILE_NOT_RUNNABLE`, the
  right node, alias, family and both actions. Assert the message makes no
  claim of missing credentials, a missing CLI or a catalog outage. In the
  same fixture include a truly unknown alias and a locally persisted profile
  whose named connection is missing and whose alias is absent from config.
  Assert `UNKNOWN_PROFILE` for the former and the named-connection finding
  for the latter with no spurious `UNKNOWN_PROFILE`. Exercise ordinary and
  interactive model consumers, a named spawn preparation alias and a group
  resolver. A profile-free node and an omitted optional spawn alias acquire
  no readiness finding. Recover the controlled catalog and drive a real
  refresh tick. After the default publishes, validate again without restarting
  and assert its readiness finding clears. Delete a different seeded default
  through the authorized profile service, reboot on the same database and
  assert validation sees it as unknown and the seed stays absent. Add a
  pending config override for a bundled alias with a missing named connection
  and assert validation gives the actual connection instead of the bundled
  login advice. Check that the validation requests themselves cause no
  discovery or provider calls. Run the subtest before implementation and
  verify the new finding and live connection assertions fail.
- [ ] In `adapter/sqlite/profile_seed.go`, expose a read-only
  `ReadPendingProfileDefinitions` over the existing journal and METHOD-S1
  per-alias records. Reuse journal decoding. Read the actual pending candidate
  (including a config-owned candidate), with the record as provenance for
  bundled aliases. Do not call `PendingProfileSeed` from validation or recreate
  a definition from an offered record. In `adapter/provider`, construct
  `NewProfileReadinessReader` over the live cache, read-only journal,
  `BundledDefaults()`, connection metadata and the shared execution gate.
  For named aliases, read a coherent view with stored rows winning over
  pending rows. Use the pending `FollowTarget.Provider` as family evidence
  for an unresolved login-backed default. Confirm a missing connection with
  `ErrConnectionNotFound`. Propagate unexpected read errors using the existing
  sanitized transport error path without a fabricated readiness diagnosis.
- [ ] In `domain/workflow`, have `ValidateWithProfileReadiness` apply this
  reader to the aliases from `ModelConsumers` after the existing authorized
  workflow load. Feed the known definition's kind into existing kind checks,
  including the group resolver check, and emit a single readiness finding
  per affected use. Use the live connection check in place of the config
  snapshot's connection pass on explicit validation, so the same absence
  is reported once. Keep the existing unknown-alias codes for genuinely
  unknown ordinary and group resolver references. Keep the validation
  envelope and use existing `apimap.ValidationResult` on both transports.
  Wire the reader in `initDomainWithModelDependencies` through `httpDeps`
  and `mcpDeps` to the explicit validate handlers, keeping authoring,
  publishing and sample seeding on their existing validation paths. Run the
  `validation` subtest and then the full root test alone.
- [ ] In the install guide's default-profiles section (`docs/install/README.md`),
  document `arb workflow validate <workflow>`, what "defined, not runnable"
  means, and how to respond to the reported family or named connection.
  Explain the one-family refusal, including profile-free `ARB-` workflows,
  and that it asks for a connection for a second model family. Explain that
  an ordinary stage pipeline whose profiles resolve on one family can run
  with that family. Keep the guide consistent with the dependency's actual
  bundled aliases and the separate judge-defaults slice.
- [ ] Run `go test ./cmd/arbitron/ -run '^TestProfileReadiness_Root$' -count=1`,
  the tests of all touched Go packages, and the slice gates. Re-run the root
  and affected packages under the race gate. Verify that the domain-to-adapter
  dependency gate passes and the change stays within the recorded scope.
