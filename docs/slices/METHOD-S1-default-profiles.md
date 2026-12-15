---
slice: METHOD-S1-default-profiles
title: A bundled list of default profiles, each created once by alias at startup
root_test: cmd/arbitron:TestBundledDefaultProfiles_Root
entry_point: initDomainWithModelDependencies
scope_paths: [domain/provider/bundled_defaults.go, domain/provider/bundled_defaults_test.go, domain/provider/profile_store.go, adapter/sqlite/profile_seed.go, adapter/sqlite/profile_seed_test.go, adapter/sqlite/migrations/042_profile_default_seed.up.sql, adapter/sqlite/migrations/042_profile_default_seed.down.sql, adapter/config/, cmd/arbitron/, docs/install/README.md, docs/slices/METHOD-S1-default-profiles.md]
produces: [BundledDefaults, EnqueueDefaultSeeds]
consumes: [SeedProfiles, SeedBatch, PendingProfileSeed, ProfilesFromConfig, ValidateSelection, initDomainWithModelDependencies]
depends_on: []
---

# METHOD-S1-default-profiles

Arbitron Method §9 step 3 (docs/ideas/arbitron-method.md §4.5), first of
three slices. It carries out decisions 0073 (upgrades), 0068 (the bundled workflows name role
aliases), 0070 (defaults follow provider tiers) and 0071 (a deleted default
stays deleted). Decision 0069 (two families) is completed by a later change:
the second family's roles, `judge` among them, follow an OpenAI tier
(decision 0072) and ship in a later slice, once the catalog can follow one.
This slice ships only roles on the Anthropic family, and none of them is a
judge: a judge on the doer's family would break 0069, and because a created
alias is never overwritten, a wrong `judge` would outlive the fix.

Today seven generic profiles are defined in the shipped config defaults
(`adapter/config/loader.go`, the `profiles` default and the fresh-install
config template) and seeded once per database: `PendingProfileSeed`
(`adapter/sqlite/profile_seed.go`) snapshots the config only while the store
has never been initialized, so a profile added in a later release never
reaches an existing install, and the config shape can't carry effort or
context window.

This slice replaces that with a bundled list in code, applied alias by alias:
every bundled alias that has never been offered to this database is offered
once at startup, through the existing pending-seed journal, so following
defaults are still resolved by `SeedBatch` and the catalog refresh retry.

## Covered, and not covered

Covered: the bundled list; a per-alias record of which bundled aliases have
been offered; offering them at startup; moving the seven generic defaults out
of the config defaults into the bundled list; the install docs.

Not covered, and not to be changed: the samples' `model_profile` values (slice
METHOD-S3); "defined, not runnable" reporting (slice METHOD-S2); the second
family's roles, `judge` among them; `SeedBatch`, `ValidateSelection` and the catalog code; anything
in `samples/`.

## Contract (owned by this plan)

- `provider.BundledDefaults() []Profile` returns the bundled list, in a fixed
  order. Every entry is `SelectionFollowing` with a `FollowTarget`, no model,
  no connection, and `Kind`, `Backend`, `Effort`, `ContextWindow` and
  `AllowedTools` set as below. The list after this slice:

  | Alias | Kind | Backend | Follows | Effort | Context | Allowed tools |
  |---|---|---|---|---|---|---|
  | default-chat | chat | | anthropic/sonnet | | | |
  | default-agent | agent | claude-code | anthropic/sonnet | | | |
  | assessor | chat | | anthropic/sonnet | | | |
  | interviewer | agent | claude-code | anthropic/opus | high | | Read, Write, Grep, Glob, Bash |
  | planner | agent | claude-code | anthropic/opus | high | | Read, Write, Grep, Glob, Bash |
  | reviewer | agent | claude-code | anthropic/sonnet | | | Read, Grep, Glob, Bash(gh:\*), Bash(git:\*) |
  | coder | agent | claude-code | anthropic/opus | | | Read, Write, Edit, Grep, Glob, Bash |
  | rescue | agent | claude-code | anthropic/opus | high | | Read, Write, Edit, Grep, Glob, Bash |

  An empty Effort or Context means the profile leaves that axis at its
  default. The first seven keep today's aliases, kinds, tiers and tools except
  where the table says otherwise (interviewer and planner move to opus with
  high effort, as the samples' interviewer and planner roles run today).

- `ProfileSeedStore` gains `EnqueueDefaultSeeds(ctx, candidates []Profile,
  configCandidates []Profile) ([]string, error)`. In one transaction, for
  each candidate alias that has no row in the new table
  `profile_default_seed(alias TEXT PRIMARY KEY, offered_at TEXT NOT NULL)`:
  record the alias; then, unless a profile with that alias exists or the alias
  is already pending, insert a candidate into `profile_seed_pending`: the
  config's candidate when `configCandidates` has that alias, otherwise the
  bundled one. It returns the aliases it enqueued. An alias already
  recorded is never offered again, so a deleted default stays deleted (0071)
  and an existing profile is never overwritten. It does not touch
  `profile_seed_state`.
- **Upgrades** (decision 0073, DR-025). Migration 042 creates the table and,
  when the `profile_seed_state` marker exists (an upgraded database), records
  as offered only those of the seven legacy aliases (`default-chat`,
  `default-agent`, `assessor`, `interviewer`, `planner`, `reviewer`, `coder`)
  that have a profile now. A legacy alias with no profile is left unrecorded,
  so it is offered once at the next boot; if the user deletes it again, it
  stays deleted (0071). `rescue` is new and is offered at the next boot. On a
  fresh database (no marker) nothing is recorded and every bundled alias is
  offered.
- **Config overrides on an initialized database.** When a bundled alias is
  first offered and `configCandidates` has it, `EnqueueDefaultSeeds` records
  the alias and enqueues the CONFIG's candidate for that alias (not the
  bundled one), unless a profile with that alias exists or it is already
  pending. So a config-defined alias reaches an initialized database once,
  even though `PendingProfileSeed` no longer reads the config there, and the
  config stays an override layer over the bundled list.

## Task 1: The bundled list

- [ ] Add `domain/provider/bundled_defaults_test.go` with
  `TestBundledDefaults_Shape`: aliases are unique; every entry is following
  with a non-empty provider and tier, no model and no connection; every entry
  passes `ValidateSelection`; the aliases are exactly the contract's table, in
  its order, with its kinds, backends, tiers, efforts and tools. Confirm it
  fails to compile.
- [ ] Add `domain/provider/bundled_defaults.go` with `BundledDefaults()`
  returning a fresh slice each call (callers may modify it). Run
  `go test ./domain/provider/ -run BundledDefaults -count=1`.

## Task 2: The per-alias record

- [ ] In `adapter/sqlite/profile_seed_test.go` add
  `TestEnqueueDefaultSeeds`, one subtest each: a new alias on an empty store is
  recorded and enqueued; an alias already recorded is neither enqueued nor
  re-recorded (also after its profile is deleted); an alias whose profile
  exists is recorded, not enqueued, and the profile is unchanged; an alias in
  `configCandidates` is recorded and its config candidate (not the bundled one) is enqueued; an alias already pending stays
  pending once; the call never creates the `profile_seed_state` marker. Add
  `TestMigration042BackfillsLegacyDefaults`: migrating a database that has the
  `profile_seed_state` marker and profiles for only some legacy aliases
  records exactly those aliases (not the missing legacy ones, not `rescue`),
  and a database without the marker records none. Confirm they fail.
- [ ] Add migration `042_profile_default_seed` (up creates the table and does
  the marker-gated backfill in the contract, down drops the table), following
  `adapter/sqlite/migrations/README.md`.
- [ ] Add `EnqueueDefaultSeeds` to the `ProfileSeedStore` port
  (`domain/provider/profile_store.go`) and implement it in
  `adapter/sqlite/profile_seed.go`. Give any test fake that implements the port
  the method. Run `go test ./adapter/sqlite/ ./domain/provider/ -count=1`.

## Task 3: Defaults come from the bundled list at startup (root test)

Config removal and startup wiring land together, so the root test's gate is
reachable within this task.

- [ ] Add the root test `cmd/arbitron:TestBundledDefaultProfiles_Root` in
  `cmd/arbitron/bundled_default_profiles_test.go`, reusing `bootShippedDefaults` and
  `shippedDefaultsCatalog` from `shipped_default_profiles_test.go` (add
  catalog models only if a tier needs one), with subtests:
  - a fresh boot stores every `BundledDefaults()` alias as a following profile
    resolved to the newest model of its tier, with the effort and context
    window the list gives, and nothing is left pending;
  - an upgraded database (profiles present, `profile_seed_state` set) from
    which the user deleted `assessor` before this release gains `rescue` and
    `assessor` at the next boot (decision 0073), its other profiles are
    unchanged, and after `assessor` is deleted again a restart does not
    recreate it;
  - an upgraded database whose `config.yaml` defines `rescue` itself gains
    the config's `rescue`, not the bundled one;
  - a bundled default deleted through the profile service is not recreated by
    a restart;
  - a profile an admin created under a bundled alias before the first boot of
    this release keeps its model, effort and revision;
  - a `config.yaml` that defines `rescue` itself seeds the config's `rescue`,
    not the bundled one.
  Confirm it fails.
- [ ] Add to `adapter/config/loader_test.go` a test that the shipped config
  defaults and the fresh-install config template define no profiles. Confirm
  it fails.
- [ ] Remove the `profiles` entries from the config defaults and from the
  fresh-install config template in `adapter/config/loader.go`; replace the
  template's profile block with a short comment: defaults are bundled and
  created once by alias at startup, an alias defined here overrides the
  bundled one, and a deleted default stays deleted. Keep the security comment
  about agent tool allowlists, now pointing at the bundled list.
- [ ] In `ds.startWork` (`cmd/arbitron/main.go`), before `SeedProfiles`, call
  `EnqueueDefaultSeeds(ctx, provider.BundledDefaults(), cfg.Profiles)`, then pass the bundled
  list along with the config candidates wherever `SeedProfiles` takes
  candidates (startup and `refresh.seedPending`), so a pending bundled seed
  can be prepared and repaired like a config one. Log the enqueued aliases at
  info. A failure returns `seeding profiles: ...` as today.
- [ ] Move the existing coverage of the shipped defaults to the bundled list,
  keeping each assertion's intent (no test is deleted or skipped):
  - `cmd/arbitron/shipped_default_profiles_test.go`
    (`TestShippedDefaultProfilesSeedOnFirstBoot`,
    `TestShippedDefaultProfilesDeferWhenCatalogDown`): read the expected
    aliases from `provider.BundledDefaults()`, not `ds.cfg.Profiles`;
  - `adapter/config/profiles_test.go`: the following-default assertions move
    to a config fixture that defines those profiles explicitly, so the
    loader's handling of following profiles stays covered;
  - `adapter/config/loader_test.go`: the kind, tool and backend checks of the
    default profiles move to `provider.BundledDefaults()` (or to the explicit
    fixture, for loader behaviour);
  - `adapter/config/sample_validation_test.go`: resolve the samples' profiles
    against the bundled list plus any explicit config, not config defaults;
  - `cmd/arbitron/generated_config_boot_test.go`: a generated config has no
    profile block, `default-chat` comes from the bundled list, and the pending
    count matches the bundled seeding.
- [ ] Run `go test ./adapter/config/ ./adapter/sqlite/ ./domain/provider/ ./cmd/arbitron/ -count=1`.

## Task 4: Docs

- [ ] In `docs/install/README.md`, add or update a "Default profiles" section:
  the bundled aliases and what each is for, that they follow Anthropic tiers
  on the Claude Code login, that each is created once by alias (an existing or
  config-defined alias wins, a deleted one stays deleted), and that the
  second model family's defaults, `judge` among them, come in a later release. Cite decisions
  0068-0071 by number.
- [ ] Run `gofmt -l domain adapter cmd` and `go vet ./domain/provider/ ./adapter/sqlite/ ./adapter/config/ ./cmd/arbitron/`.
