---
slice: METHOD-S3F-stage-sample-notes
title: Correct the bundled stage sample profile guidance
root_test: cmd/arbitron:TestStageSampleSeedingNote_Root
entry_point: initDomainWithModelDependencies
depends_on: [METHOD-S3-sample-roles]
scope_paths:
  - docs/slices/METHOD-S3F-stage-sample-notes.md
  - cmd/arbitron/
  - docs/install/README.md
produces: []
consumes: [initDomainWithModelDependencies]
risk: R2
---

# METHOD-S3F — Stage sample profile notes

METHOD-S3 converted the shipped stage samples to the aliases supplied by
METHOD-S1 and METHOD-S5 (decisions 0068, 0069 and 0167–0169). Two pieces of
guidance still describe the old aliases. The default `interviewer` follows
Anthropic Opus and inherits the configured agent backend. The `judge` and
`second-judge` defaults use Codex and follow `openai/sol`.

On this base, `arb workflow validate <workflow>` reports profile validation
errors, including unknown aliases and missing named connections. METHOD-S2's
readiness report has yet to land, so the guidance should refer to profile
validation without claiming comprehensive runtime readiness. The guidance
applies to the shipped samples, since existing seeded copies and stored
profiles are preserved under decisions 0068 and 0071.

Risk is R2 (composition-root paths in `scripts/arb/lib/risk.sh`; the install
docs are R1). Limit the task to `cmd/arbitron/sample_seed_notes_test.go`,
`cmd/arbitron/main.go` and `docs/install/README.md`.

## Task 1 — Update the seeding note and Codex example

- [ ] Add `cmd/arbitron:TestStageSampleSeedingNote_Root` in `cmd/arbitron/sample_seed_notes_test.go`.
  Use `keyFreeConfigRoot` for isolated config, database, workspace and log
  paths. Copy the real `samples/spec/` and `samples/_lib/` into a temporary
  sample source, enable sample seeding with `ARBITRON_SAMPLES_SEED` and
  `ARBITRON_SAMPLES_SOURCEDIR`, and set the log level to info. Reuse the
  fake Claude, fake Codex and catalog fixtures from
  `TestBundledStageSamplesValidateAfterBoot` so the test requires no
  installed harnesses, credentials or external network calls. Call
  `initDomainWithModelDependencies(ctx, configPath, judgeCatalogDeps(t, &shippedCatalog{}))`
  directly in the root test and register `ds.Close` for cleanup. Call
  `ds.Start(ctx)` and require success. Confirm that `spec` was published
  by the real seeder using `ds.publishedRepo.PublicationOf`.
  Close the stack and decode its JSON log records from the configured
  log file. Require at least one info record with `msg` equal to
  `sample workflow seeding complete`. For every such record, independently
  require its `profiles_note` to contain `bundled default role aliases`,
  the example aliases (`interviewer`, `coder`, `judge`) and the command
  `arb workflow validate <workflow>` for each workflow to check profile
  errors on this install. Reject the old `DB-only admin profiles` and
  `create them before running` instructions. Run
  `go test ./cmd/arbitron/ -run '^TestStageSampleSeedingNote_Root$' -count=1`
  before editing the production line and confirm that it fails on the
  stale note after successful seeding.
- [ ] In `cmd/arbitron/main.go`, change only the `profiles_note` value in
  the successful sample seeding log in `initDomainWithModelDependencies` to
  `the shipped feature-pipeline stage samples and legacy-feature-pipeline use bundled default role aliases (e.g. interviewer, coder, judge). Run arb workflow validate <workflow> for each workflow to check for profile errors on this install`.
  Preserve the log message, level, attribute name and seeding paths.
  Rerun the root test and confirm it passes.
- [ ] In `docs/install/README.md`, in step 3 of the Codex backend section,
  replace the feature-pipeline `interviewer` example with a separate
  sentence stating that the bundled `judge` and `second-judge` defaults use
  `backend: codex` and follow the `openai/sol` tier. Retain the instructions
  for configuring a Codex profile and the explanation that the backend
  axis is independent of the provider/connection. Verify the wording
  against `provider.BundledDefaults()` and decision 0169.
- [ ] Format the new Go test and run
  `go test ./cmd/arbitron/ -count=1`. Review the diff for the three named
  files and confirm the changes are limited to the log note, its test and
  the Codex example.
