---
slice: METHOD-S5-second-family-defaults
title: Bundle the two OpenAI judge profiles
depends_on: [METHOD-S1-default-profiles]
root_test: cmd/arbitron:TestBundledJudgeDefaults_Root
entry_point: initDomainWithModelDependencies
scope_paths: [adapter/config/loader_test.go, domain/provider/bundled_defaults.go, domain/provider/bundled_defaults_test.go, cmd/arbitron/, docs/install/README.md, docs/install/upgrading.md, docs/slices/METHOD-S5-second-family-defaults.md]
produces: []
consumes: [BundledDefaults, EnqueueDefaultSeeds, SeedProfiles, initDomainWithModelDependencies, modelidentity.ClassifyFamily]
---

# METHOD-S5-second-family-defaults

Complete the two-family defaults of decision 0069 and Arbitron Method §4.5
and §9 step 3. Build after METHOD-S1 has landed. This slice supplies the judge
profiles for METHOD-S4's build gate. METHOD-S4 proves through the booted
service that every role its bundled workflows reference resolves and that
each judge's model family differs from its paired doers' families (0085).
This slice tests the profiles through startup independently of the samples.

## The bundled profiles

Append these two entries, in this order, to `provider.BundledDefaults()` in
`domain/provider/bundled_defaults.go`. Both entries have `SelectionFollowing`,
`FollowTarget` set as shown, and empty `Model` and `ConnectionRef`. They use
the local Codex subscription route.

| Alias | Kind | Model family | Backend | Follows | Effort | Context window | Allowed tools |
|---|---|---|---|---|---|---|---|
| `judge` | `agent` | OpenAI | `codex` | `openai/sol` | `high` | Default (`ContextWindow` empty) | `Read`, `Write`, `Grep`, `Glob`, `Bash` |
| `second-judge` | `agent` | OpenAI | `codex` | `openai/sol` | `medium` | Default (`ContextWindow` empty) | `Read`, `Write`, `Grep`, `Glob`, `Bash` |

The primary judge takes its effort from `ARB-judge-gpt`. The second judge
takes its effort from ARB-fix's live second review on `ARB-judge-sonnet`.
[ARB workflows design §8](../designs/2026-11-30-arb-workflows-design.md#8-model-routing),
[2026-12-02 orchestrator journal](../state/orchestrator/journal/2026-12-02.md).

Both judges use the default context window, the only tier listed in the
bundled Codex capability rules (`adapter/config/capabilities.default.yaml`).
The exact tool list is
from the method session's 2026-12-22 read of the live `ARB-judge-gpt`,
`ARB-judge-sonnet`, `ARB-judge-opus` and `ARB-judge-deepseek` profiles. The
list describes the tools the profile is meant to use.

METHOD-S1's role table places both judges in the judge family. Decision 0076
keeps the live second review on Claude for the live DeepSeek or GLM doers.
The bundled `coder`, `rescue` and `toil` use Anthropic. Follow `AGENTS.md` and
classify the vendor of the resolved model after stripping routing prefixes.
The two judge aliases supply one eligible judge family on a stock install.
The distinct-family R3 panel rule and METHOD-S4's one-eligible-family routing
still apply (0102, 0109, 0110, 0141).

## Model selection and startup

- Use `openai/sol` following under 0070 and 0072 (DR-024). The 2026-12-18
  note to 0072 records that Codex's account model list is readable without
  a model call. On this base, `adapter/codex/account_models.go` reads exact
  `.models[].slug` entries from `models_cache.json` in the selected Codex
  home before the usability probe can launch. The configured catalog source
  supplies entries independently. `adapter/modelcatalog/normalizer.go`
  contains #171's fix for same-lab alias rows, and
  `domain/modelidentity/policy_seed.go` supplies the OpenAI `sol` tier.
  `TestModelRefreshRootCodexAgentRouteProvesCandidateFromRollout` exercises
  the subscription route's existing tier following with exact rollout
  evidence. Reuse this path for the bundled rows. The cache read checks
  account eligibility and the existing usability probe proves actual
  execution.
- Decision 0077 records `gpt-6.2-sol` as the interim pin for the live
  `ARB-judge-gpt` and `ARB-rescue-sol` profiles until promotion and live
  following are verified on pi and Codex. The bundled judges use the Codex
  route under 0072. The fixture tests here verify the bundled route. The
  live confirmation in 0077 governs switching the two live profiles.
- METHOD-S1's startup enqueuer and pending-seed retry consume the extended
  list through the existing `cmd/arbitron` wiring. Offer each alias once
  per database on the first startup that includes it, independently of
  `profile_seed_state` and the other alias. A stored profile wins, an
  explicit config candidate wins when METHOD-S1 seeds a missing alias,
  and a deleted alias with an offer record stays deleted (0071). A following
  seed awaits an eligible model through METHOD-S1's existing retry path.

This slice covers the two list entries, their boot-path proof and the
install docs. Readiness reporting and one-family refusal belong to
METHOD-S2. Sample profile names and sample routing belong to METHOD-S3 and
METHOD-S4. Live ARB profiles and all of `samples/` are outside this slice.
Within `cmd/arbitron/`, change only the test files named below.

## Task 1: Seed the two bundled judge profiles

- [x] Add `cmd/arbitron:TestBundledJudgeDefaults_Root` in
  `cmd/arbitron/bundled_judge_defaults_test.go`. Call
  `initDomainWithModelDependencies` directly in the fresh subtest and call
  `ds.Start(ctx)` so the real profile service, cache, SQLite store, path
  inventory, and scheduled seed retry run together. Use the generated config
  via METHOD-S1's `keyFreeConfigRoot`, set `ARBITRON_SAMPLES_SEED=false`, use
  `useFakeClaude`, and follow the existing `codexProbeScript` and
  `writeCodexAccountModels` fixtures for a local fake binary, isolated
  `CODEX_HOME` and exact rollout evidence. Replace only external I/O using
  the existing seams. Use no credentials, installed harnesses, or network
  calls. Run `go test ./cmd/arbitron/ -run '^TestBundledJudgeDefaults_Root$' -count=1`
  and confirm the root fails on missing bundled judge aliases. Cover the
  following cases.
  - Fresh install with no judge entries in config. Serve the existing
    Anthropic catalog fixture plus OpenAI Sol entries for `gpt-6.1-sol`,
    `gpt-6.2-sol` and the newer `gpt-6.3-sol`, with ordered release dates.
    List only the first two in the account cache. After `Start` and the
    first scheduled seed retry, read both profiles through `ds.profileSvc`
    with `adminCtxForLocalUser`, and resolve both through
    `ds.profileResolver`. Assert the table's exact values independently of
    `BundledDefaults()`, with stored `ContextDefault` and concrete model
    `gpt-6.2-sol` for both. Assert that a Codex usability probe ran for
    `gpt-6.2-sol` and that `gpt-6.3-sol` never reached the process, even
    though it was in the catalog. Require each alias's offer record and
    absence from the pending journal. Classify the resolved models with
    `modelidentity.ClassifyFamily` and assert both judges are `openai` and
    each of `coder`, `rescue` and `toil` is `anthropic`.
  - Upgrade and deletion, table-driven with each judge alias as the
    pre-existing one in turn. Use METHOD-S1's `prepareRootDB` with its
    current schema, a `profile_seed_state` marker, and a distinguishable
    stored profile for that alias (pinned `gpt-6.1-sol`, Codex, low effort,
    tools `Read`). Begin with neither judge alias recorded as offered and
    the other alias missing. Start with a healthy catalog and account
    fixture. Assert the stored profile's settings and revision are
    preserved, the missing alias now follows `openai/sol` on Codex, and
    both aliases are recorded. Delete both through `ds.profileSvc.Delete`,
    close the stack and restart on the same database with the same healthy
    fixtures. Assert both remain absent from the service and the pending
    journal and retain their offer records.
  - Config precedence on a fresh database. Define `judge` explicitly in
    config as an agent pinned to `gpt-6.1-sol` on Codex with tools `Read`.
    After boot with the healthy fixtures, assert the service and resolver
    see that override and `second-judge` follows the bundled selection.
- [x] Extend the fixed expected rows in `TestBundledDefaults_Shape` in
  `domain/provider/bundled_defaults_test.go` and confirm the test fails
  with the two rows absent. Put the expected provider in each row so the
  test still checks `anthropic` for the existing aliases and checks `openai`
  for both judges. Have the selection fixture supply a fixed OpenAI Sol
  candidate for OpenAI rows so it can still exercise `ValidateSelection`
  for every entry. Retain the independent assertions for order, unique
  aliases, empty model and connection, and valid following selections.
- [ ] Append the two rows to `BundledDefaults()` using the table. The
  existing production call to `EnqueueDefaultSeeds` supplies both rows.
  Confirm `go test ./domain/provider/ -run '^TestBundledDefaults_Shape$' -count=1`
  and `go test ./cmd/arbitron/ -run '^TestBundledJudgeDefaults_Root$' -count=1`
  pass.
- [ ] With both new rows appended, run
  `go test ./adapter/config/ -run '^TestLoad_DefaultProfileRegistry_FeaturePipelineDefaults$' -count=1`
  before editing `adapter/config/loader_test.go`. Confirm the test fails
  because it expects both judges to follow Anthropic. Update that test
  to require both aliases and assert the table's exact rows independently
  of `BundledDefaults()`: both are agents on `codex` with
  `SelectionFollowing` targeting `openai/sol`, empty model, connection
  and context window, and tools `Read`, `Write`, `Grep`, `Glob`, `Bash`
  in that order. Expect high effort for `judge` and medium for
  `second-judge`. Retain the following and Anthropic checks for the
  existing entries and the feature-pipeline role assertions. Rerun the
  focused test and confirm it passes.
- [ ] With the new rows in place and before changing METHOD-S1's boot
  tests, run
  `go test ./cmd/arbitron/ -run '^(TestShippedDefaultProfilesSeedOnFirstBoot|TestBundledDefaultProfiles_Root|TestGeneratedDefaultConfigBootsAndRepairsPendingSeedRoot)$' -count=1`
  and confirm the failures come from unexpected aliases in the shipped
  list, unresolved judges in the root's fresh boot, and judge seeds
  left pending after the upgrade boot. In
  `cmd/arbitron/shipped_default_profiles_test.go`, extend the
  shared healthy catalog fixture and the independent
  `shippedDefaultsWant` expectations with `gpt-6.2-sol` for both judges.
  Use the same fake Codex setup for healthy boots that require all
  defaults to settle. Use METHOD-S1's `keyFreeConfigRoot` in
  `bootShippedDefaults`. In `cmd/arbitron/bundled_default_profiles_test.go`,
  extend `bundledRootModel` with `gpt-6.2-sol` for both judges and
  `bundledRootEffort` with high for `judge` and medium for
  `second-judge`. Use the healthy Codex fixture for the full-list boot.
  In `cmd/arbitron/generated_config_boot_test.go`, give
  `TestGeneratedDefaultConfigBootsAndRepairsPendingSeedRoot` the healthy
  Codex fixture for the upgrade boot so its empty-pending assertion still
  checks the whole journal. Preserve the Anthropic assertions and the
  exact pending-alias assertion in the catalog-down test. Rerun the
  focused boot tests and confirm they pass.
- [ ] In `docs/install/README.md`'s "Default profiles" section, update the
  bundled profile and role tables for both entries, replacing the note
  that the judge defaults ship later. Describe their Codex subscription
  login prerequisite, following `openai/sol`, effort, context and intended
  tools. Link to the existing Codex setup section. State that the two
  aliases share a judge family, so they supply one family for the panel
  rule. In `docs/install/upgrading.md`'s bundled-defaults section, note
  that the release adding the judge aliases offers each once, including
  on existing installs, with existing profiles preserved, config
  precedence as described there, and deletions honored. Cite 0069, 0071
  and 0072 where applicable.
- [ ] Run `go test ./adapter/config/ ./domain/provider/ ./cmd/arbitron/ -count=1` and check
  both install docs against the profile table and lifecycle above.
