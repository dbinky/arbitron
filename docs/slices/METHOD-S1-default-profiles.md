---
slice: METHOD-S1-default-profiles
title: A bundled list of default profiles, each created once by alias at startup
root_test: cmd/arbitron:TestBundledDefaultProfiles_Root
entry_point: initDomainWithModelDependencies
scope_paths: [domain/provider/bundled_defaults.go, domain/provider/bundled_defaults_test.go, domain/provider/profile_store.go, adapter/sqlite/profile_seed.go, adapter/sqlite/profile_seed_test.go, adapter/provider/interactive_stream_selector_test.go, adapter/sqlite/migrations/042_profile_default_seed.up.sql, adapter/sqlite/migrations/042_profile_default_seed.down.sql, adapter/config/, cmd/arbitron/, docs/install/README.md, docs/install/upgrading.md, docs/slices/METHOD-S1-default-profiles.md]
produces: [BundledDefaults, EnqueueDefaultSeeds, DefaultSeedEnqueuer, LegacyStockProfiles, FrozenPendingSeeds]
consumes: [SeedProfiles, SeedBatch, PendingProfileSeed, ProfilesFromConfig, ValidateSelection, initDomainWithModelDependencies]
depends_on: []
---

# METHOD-S1-default-profiles

Arbitron Method §9 step 3 (docs/ideas/arbitron-method.md §4.5), first of
three slices. It carries out decisions 0124 (the doer and rescue tiers), 0073 (upgrades), 0068 (the bundled workflows name role
aliases), 0070 (defaults follow provider tiers) and 0071 (a deleted default
stays deleted). Decision 0069 (two families) is completed by a later change:
the second family's roles, `judge` among them, ship in a later slice that
follows an OpenAI tier once the catalog can discover one, or, if Codex cannot
list its models without a model call, ships pinned defaults as a stated
exception to decision 0070 (decision 0072, DR-024).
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
been offered; offering them at startup; keeping the one-time config snapshot
from re-adding a recorded bundled alias; a config alias winning over a
bundled one that is still pending; moving the seven generic defaults out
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
  | default-agent | agent | | anthropic/sonnet | | | |
  | assessor | chat | | anthropic/sonnet | | | |
  | interviewer | agent | | anthropic/opus | high | | Read, Write, Grep, Glob, Bash |
  | planner | agent | claude-code | anthropic/opus | high | | Read, Write, Grep, Glob, Bash |
  | reviewer | agent | | anthropic/sonnet | | | Read, Grep, Glob, Bash(gh:\*), Bash(git:\*) |
  | coder | agent | claude-code | anthropic/sonnet | | | Read, Write, Edit, Grep, Glob, Bash |
  | rescue | agent | claude-code | anthropic/opus | medium | | Read, Write, Edit, Grep, Glob, Bash |

  An empty Effort or Context means the profile leaves that axis at its
  default. An empty Backend on an agent means the profile inherits the
  deployment's `llm.defaultagentbackend`, exactly as today's `default-agent`,
  `interviewer` and `reviewer` do; only `coder` and `planner` pin
  `claude-code` today, and the new `rescue` and `toil` pin it too because
  they follow Anthropic models. A fresh install or an upgrade that offers one
  of the inheriting aliases therefore never bypasses the deployment's chosen
  backend. The first seven keep today's aliases, kinds, tiers and tools except
  where the table says otherwise (interviewer moves from the sonnet tier to
  opus; planner is already on opus; both gain high effort, as the samples'
  interviewer and planner roles run today; coder moves from the opus tier to
  sonnet, decision 0124). `rescue` follows opus at medium effort, so two
  strikes move a task from the sonnet doer to a stronger model (decision 0124,
  DR-052). An upgraded install keeps the `coder` it has: existing profiles are
  never overwritten.
  One more row, after `rescue`:

  | Alias | Kind | Backend | Follows | Effort | Context | Allowed tools |
  |---|---|---|---|---|---|---|
  | toil | agent | claude-code | anthropic/haiku | | | Read, Edit, Grep, Glob, Bash |

- **The roles of decision 0068, and the alias each maps to.** 0068 leaves the
  final names to this slice; it keeps today's aliases and adds two, so the
  list stays short (nine aliases; 0068: "about seven profiles, not 32").

  | 0068 role | Alias | Family |
  |---|---|---|
  | planner | `planner` | doer family (Anthropic) |
  | doer | `coder` | doer family |
  | rescue | `rescue` | doer family |
  | interviewer | `interviewer` | doer family |
  | toil | `toil` | doer family (0069: "doers and toil on one") |
  | judge | `judge`, in the second-family slice (0072) | judge family (OpenAI) |
  | second-judge | in the second-family slice (0072) | judge family |

  `reviewer`, `assessor`, `default-chat` and `default-agent` are today's
  generic aliases, kept for compatibility with existing installs and with
  workflows that name them (0073); no shipped stage sample names them, and
  remapping the samples to role aliases is METHOD-S3's work. `reviewer` is a
  doer-family reviewer, never a judge.

- A new port `DefaultSeedEnqueuer` in `domain/provider/profile_store.go`
  (separate from `ProfileSeedStore`, so no existing fake changes) with
  `EnqueueDefaultSeeds(ctx, candidates []Profile,
  configCandidates []Profile, legacyStock []Profile) ([]string, error)`, implemented only by the
  sqlite `ProfileRepo`. It uses a new table
  `profile_default_seed(alias TEXT PRIMARY KEY, offered_at TEXT NOT NULL,
  source TEXT NOT NULL DEFAULT '' CHECK (source IN ('', 'bundled', 'config')),
  config_json TEXT)`.
  `source` says what the enqueuer put in `profile_seed_pending` for that
  alias: `bundled`, `config`, or nothing (`''`). In one transaction, for each
  candidate alias that has no row in `profile_default_seed`: record the alias;
  then, unless a profile with that alias exists or the alias is already
  pending, insert a candidate into `profile_seed_pending` (after any existing
  row, in candidate order): the config's candidate when `configCandidates`
  has that alias (`source = 'config'`), otherwise the bundled one
  (`source = 'bundled'`). An alias recorded without an insert keeps
  `source = ''`. In the same transaction, for every recorded alias (new or
  already recorded) it sets `config_json` to the profile JSON of the first
  `configCandidates` entry for that alias, serialized exactly as
  `profile_seed_pending.profile_json` is, or to NULL when this boot's config
  does not define the alias. It returns the aliases it enqueued. An alias already
  recorded is never offered again, so a deleted default stays deleted (0071)
  and an existing profile is never overwritten. It does not touch
  `profile_seed_state`.
- **The record is authoritative for bundled aliases.** `SeedBatch` hands
  `SeedProfiles`' candidates to `PendingProfileSeed`, which takes its
  one-time snapshot of them when the `profile_seed_state` marker is absent.
  With the bundled list in that candidate list, the snapshot would re-insert
  a bundled alias the record has already settled (offered and deleted, or
  recorded without an insert). So `PendingProfileSeed`
  (`adapter/sqlite/profile_seed.go`) drops, before it decides whether to
  take its one-time snapshot, every candidate whose alias has a row in
  `profile_default_seed`. The marker guard then sees only the remaining
  (unrecorded) candidates: it writes `profile_seed_state` and snapshots
  them only when at least one remains, so a boot whose candidates are all
  recorded bundled aliases (for example a fresh install with `profiles: []`
  and the catalog down) leaves the marker unset, and a config-only alias
  added before a later boot is still snapshotted then. The existing
  stored-profile guard (the marker is written whenever a profile exists)
  runs first, unchanged. The snapshot appends after the journal: its rows
  take positions after the highest `position` already in
  `profile_seed_pending` (from 0 when it is empty), in candidate order, as
  `EnqueueDefaultSeeds` already does, so bundled rows enqueued earlier at
  this boot and config-only rows never share a position, and the journal's
  order (bundled first, then the snapshot) survives a reopen. Because
  `startWork` calls `EnqueueDefaultSeeds` with every bundled alias before
  `SeedProfiles`, every bundled alias is recorded by then: bundled aliases
  enter the journal only through `EnqueueDefaultSeeds`, and the snapshot
  still takes config-only aliases on a marker-free database, as today. The
  pending read and `SeedBatch` are unchanged, so
  config-first repair (below) sees every candidate except the bundled one
  of a protected pending alias.
- **Upgrades** (decision 0073, DR-025). Migration 042 creates the table and,
  when the `profile_seed_state` marker exists (an upgraded database), records
  as offered (`source = ''`) only those of the seven legacy aliases
  (`default-chat`, `default-agent`, `assessor`, `interviewer`, `planner`,
  `reviewer`, `coder`) that have a profile now. A legacy alias with no
  profile is left unrecorded, so it is offered once at the next boot; if the
  user deletes it again, it stays deleted (0071). `rescue` and `toil` are new
  and are offered at the next boot. On a fresh database (no marker) nothing is
  recorded and every bundled alias is offered.
- **Legacy pending rows (ruling).** Before this release `PendingProfileSeed`
  journaled the shipped config defaults and explicit `config.yaml` profiles
  alike, with no record of which was which, so a row that survives an
  upgrade (for example the stock `coder`, frozen during a catalog outage)
  has no known origin. Ruling, decision 0129 (the owner's answer to DR-055, option 1A:
  treat such a row as stock), consistent with docs/ideas/arbitron-method.md
  §4.5 ("an alias defined in `config.yaml` wins over the bundled default") and
  the frozen-original rule, which protects one config snapshot from a
  later one: a legacy pending row whose profile equals, field for field
  (`reflect.DeepEqual`), the shipped default of the release before this one
  for that alias is treated as a bundled candidate; any other legacy row is
  a config snapshot, protected like a `config` one by the rule below (its
  bundled candidate is left out if it is a well-formed following
  selection; otherwise it is repairable as today). The shipped defaults of the release
  before this one are the profile entries this slice removes from the
  loader's defaults; they stay in `adapter/config/loader.go` as
  `LegacyStockProfiles() []domainconfig.ProfileConfig`, used only for this
  classification, and `startWork` passes them, mapped by
  `ProfilesFromConfig`, as `legacyStock`. In its transaction
  `EnqueueDefaultSeeds`, for every recorded alias whose `source` is `''`,
  that has no profile, and whose pending row's profile equals that alias's
  `legacyStock` entry, rewrites that pending row (position kept) to the
  first config candidate for the alias with `source = 'config'` when
  `configCandidates` has one, and otherwise to the alias's current
  `candidates` (bundled) entry with `source = 'bundled'`. A pending stock
  row was never stored, so the install lacks that profile, and decision 0124
  seeds the current bundled candidate wherever an install lacks the
  alias: a stock pending `coder` becomes the Sonnet `coder`, not the old
  Opus one. Only stored profiles are never re-pointed. Consequence: an
  explicit config profile identical to the old stock default is
  indistinguishable from it and is treated the same. While that alias is
  still in `config.yaml` at the upgrade, the config candidate is what gets
  seeded, so the choice holds. If the alias was removed from `config.yaml`
  before the upgrade while its row was still pending, the row is replaced
  by the current bundled candidate: an explicitly chosen Opus `coder`
  becomes the Sonnet one. An admin can re-point it at any time (0124).
- **Config overrides on an initialized database.** When a bundled alias is
  first offered and `configCandidates` has it, `EnqueueDefaultSeeds` records
  the alias and enqueues the CONFIG's candidate for that alias (not the
  bundled one), unless a profile with that alias exists or it is already
  pending. So a config-defined alias reaches an initialized database once,
  even though `PendingProfileSeed` no longer reads the config there, and the
  config stays an override layer over the bundled list.
- **Ruling: a config profile beats a pending bundled one.** An alias defined
  in `config.yaml` always wins over the bundled default for that alias,
  including when the bundled candidate is still pending after a catalog
  outage. Source: docs/ideas/arbitron-method.md §4.5, last bullet ("The
  config file stays an override layer: an alias defined in `config.yaml` wins
  over the bundled default."). The journal's frozen-original rule (the
  comment in `SeedBatch`, `domain/provider/seed_batch.go`: "A valid original
  stays frozen, so later config edits never re-seed it") governs only two
  config snapshots of the same alias: it keeps one config edit from replacing
  an earlier one. A bundled candidate is not a config snapshot, so the rule
  does not protect it. The step: in the same `EnqueueDefaultSeeds`
  transaction, for each alias of `configCandidates` whose
  `profile_default_seed` row has `source = 'bundled'`, that still has a
  `profile_seed_pending` row, and that has no profile, rewrite that row's
  `profile_json` to the config candidate (position kept) and set
  `source = 'config'`. The aliases replaced are returned with the enqueued
  ones. The next `SeedBatch` (the recovery tick, or startup for a pinned
  candidate) seeds the config's profile. A pending row with `source = ''`
  (a legacy config snapshot) or `source = 'config'` is never rewritten by
  this step. The one exception is the legacy ruling above: a
  `source = ''` row whose profile equals its alias's `legacyStock` entry,
  with no profile stored, is converted by that earlier step in the same
  transaction; a `source = ''` row that differs from its `legacyStock`
  entry is never rewritten. `SeedBatch` is not changed: it still repairs an
  invalid pending original through `ReplaceProfileSeed`, whatever its
  source, as the legacy-`rescue` subtest requires. Config is read only at boot, so the override
  takes effect at the restart that loads the edited `config.yaml`.
- **A repair records its source in the same write.** `SeedBatch` calls
  `ReplaceProfileSeed` under the mutation lease, which is not a database
  transaction, and only then creates the profile, so a repair can commit
  while the profile write fails. The sqlite `ReplaceProfileSeed`
  (`adapter/sqlite/profile_seed.go`) therefore updates, in the same
  transaction as the pending-row rewrite, the alias's
  `profile_default_seed.source` when the alias has a row there: `config`
  when the replacement's serialized JSON equals that row's `config_json`
  (the first config candidate of this boot), otherwise `bundled`. This is
  the replacement's actual source, not a guess from its values: `SeedBatch`
  takes the first candidate for an alias from the config-first list, so a
  replacement equal to the config's candidate came from the config, even
  when the config's profile is identical to the bundled one. An alias with
  no `profile_default_seed` row (a config-only alias) is rewritten as today
  and gets no row. So a pending candidate repaired from the bundled list
  always carries `source = 'bundled'`, and the next boot whose config
  defines the alias replaces it (the ruling above), even if the profile
  write after the repair failed; a candidate repaired from the config stays
  `config`, and so protected from its bundled candidate. The `ProfileSeedStore` port and `SeedBatch` are
  unchanged.
- **First match wins for a duplicate config alias.** `configCandidates` can
  name an alias twice (`ProfilesFromConfig` keeps duplicates). Like
  `PendingProfileSeed` and `SeedBatch` ("first duplicate alias wins, as in
  the journal"), `EnqueueDefaultSeeds` uses the FIRST config candidate for
  an alias, both when it first enqueues the alias and when it replaces a
  pending `bundled` row, so every path seeds the same candidate.
- **A deleted profile drops its pending seed.** Today deleting a profile
  leaves any `profile_seed_pending` row for its alias, and `SeedBatch`
  (startup and the refresh retry) then re-creates it: a default deleted during
  a catalog outage comes back. Migration 042 also adds
  `CREATE TRIGGER profiles_clear_seed_on_delete AFTER DELETE ON profiles
  BEGIN DELETE FROM profile_seed_pending WHERE alias = OLD.alias AND
  EXISTS (SELECT 1 FROM profile_default_seed WHERE alias = OLD.alias); END;`
  (down drops it). It is scoped to recorded default aliases (decision 0071:
  a deleted default stays deleted): deleting an admin-created profile that
  shares a config-only alias, which has no `profile_default_seed` row,
  leaves that alias's pending seed alone, as today. The trigger is like `profiles_revision_floor_on_delete` (migration 031):
  atomic with every delete path, with no Go change.
- **Config first, everywhere.** `SeedBatch` takes the first candidate for each
  alias both when it journals and when it repairs an invalid pending original,
  so `startWork` builds the candidate list once as the mapped config profiles
  (`ProfilesFromConfig`) followed by the `BundledDefaults()` entries, leaves
  out the bundled candidate of every alias with a protected pending seed
  (below), and
  passes that same list to
  `SeedProfiles` at startup and in `refresh.seedPending`. It passes the
  mapped config profiles (not `cfg.Profiles`) to `EnqueueDefaultSeeds`.
- **A config seed is not replaced by the bundled default.** `SeedBatch`
  repairs a pending original from the first current candidate for its
  alias after ANY preparation error, including a temporary one (the catalog
  cannot prove the model yet). Once a config-owned default's `config.yaml`
  entry is removed, that first candidate is the bundled entry, so during a
  partial catalog outage (the bundled tier can be prepared, the config one
  cannot) the bundled default would replace the user's own pending choice.
  So a new port method `FrozenPendingSeeds(ctx) ([]string, error)` on
  `DefaultSeedEnqueuer`, implemented by the sqlite `ProfileRepo` and called
  by `startWork` right after `EnqueueDefaultSeeds`, returns every alias
  whose `profile_seed_pending` original is a well-formed following
  selection (`provider.NormalizeSelection` accepts it and its
  `SelectionMode` is `following`: the only shape whose preparation reads
  the catalog, so the only one an outage can block) and whose
  `profile_default_seed.source` is `config` or `''`. A `''` row still
  pending at that point is a legacy config snapshot, or a stock-equal
  legacy row whose alias already has a stored profile: `EnqueueDefaultSeeds`
  has already converted every legacy row equal to its stock default for an
  alias with no stored profile (decision 0129), and leaves the stock-equal
  row of an alias with a stored profile in place, which `SeedBatch` then
  clears (it completes the pending row of an alias whose profile exists,
  without preparing it), so leaving its bundled candidate out changes
  nothing for it. `startWork` leaves the bundled candidate for those
  aliases out of the list, and only that one. Everything else is today's
  behaviour. A `config.yaml` candidate is never left out: `SeedBatch` keeps
  the first candidate for each alias (config first), and only when the
  pending original fails preparation does it consider that candidate,
  replacing the original with it if it differs and itself prepares. So a
  current config entry replaces a pending original only when both hold:
  the original cannot be prepared (for any reason, including an outage)
  and the entry can. A later revalidation or write failure after the
  original has prepared does not select the replacement. This holds for
  every pending original, protected or not. The bundled candidate repairs
  an original only when the original is not protected (it is recorded as
  `bundled`, or is pinned or malformed, which no outage blocks), it fails
  preparation, the bundled candidate prepares, and there is no current
  config candidate for its alias (a config candidate comes first and is the
  only one `SeedBatch` considers). One case is left to an admin: a
  config-owned (or legacy) following original that can never be stored (for example
  on a connection that allows only pinned profiles) whose `config.yaml`
  entry has been removed stays pending, since its only candidate would be
  the bundled one. An alias with no pending row keeps all its candidates,
  so the one-time snapshot and its recorded-alias filter still see them.
  `SeedBatch` is unchanged. The list is computed once per boot; config is
  read only at boot too.

## Task 1: The bundled list

- [x] Add `domain/provider/bundled_defaults_test.go` with
  `TestBundledDefaults_Shape`: aliases are unique; every entry is following
  with a non-empty provider and tier, no model and no connection; every entry
  passes `ValidateSelection`; the aliases are exactly the contract's rows (the table plus `toil`), in
  their order, with its kinds, backends, tiers, efforts and tools; and
  every entry's `ContextWindow` is empty (the contract's Context column is
  empty for all nine aliases, so each leaves the axis at its default),
  asserted per alias against that fixed expectation, not against another
  call of `BundledDefaults()`. Confirm it
  fails to compile.
- [x] Add `domain/provider/bundled_defaults.go` with `BundledDefaults()`
  returning a fresh slice each call (callers may modify it). Run
  `go test ./domain/provider/ -run BundledDefaults -count=1`.

## Task 2: The per-alias record

- [ ] In `adapter/sqlite/profile_seed_test.go` add
  `TestEnqueueDefaultSeeds` (on `setupTestDB`), one subtest each: a new alias
  on an empty store is recorded with `source = 'bundled'` and enqueued; an
  alias already recorded is neither enqueued nor re-recorded (also after its
  profile is deleted); an alias whose profile exists is recorded with
  `source = ''`, not enqueued, and the profile is unchanged; an alias in
  `configCandidates` is recorded with `source = 'config'` and its config
  candidate (not the bundled one) is enqueued; an alias already pending stays
  pending once, with `source = ''`; the call never creates the
  `profile_seed_state` marker.
- [ ] In the same file add `TestEnqueueDefaultSeedsConfigReplacesPendingBundled`,
  one subtest each: a pending row enqueued as `bundled` is rewritten to the
  config candidate by a later call that has the alias in `configCandidates`,
  keeps its position, gets `source = 'config'`, and the alias is returned; a
  pending row with `source = 'config'` is not rewritten by a different
  config candidate by this step (`SeedBatch` alone may replace it, only
  when it fails preparation); a pending row with
  `source = ''` (a legacy snapshot whose profile explicitly differs from
  the `legacyStock` entry passed for its alias) is not rewritten; nothing is inserted
  when the `bundled` row is no longer pending.
- [ ] In the same file add `TestEnqueueDefaultSeedsLegacyStockRow`, one
  subtest each, with alias `coder` recorded (`source = ''`) and a valid
  pending `coder` row: when the row equals `coder`'s `legacyStock` entry
  and `configCandidates` has a different `coder`, the call replaces the
  pending row with the config candidate (position kept) and sets
  `source = 'config'`; when it equals the `legacyStock` entry and there is
  no config `coder`, the call replaces the pending row with `coder`'s
  `candidates` entry (following `anthropic`/`sonnet`) and sets
  `source = 'bundled'`; when it differs from the `legacyStock` entry, a
  config `coder` does not replace it and `source` stays `''`; when a
  `coder` profile is stored, nothing changes.
- [ ] In the same file add `TestDefaultSeedWritesAreAtomic`: five cases
  (the four operations below, the legacy conversion counted once per
  destination), each making two writes, with one subtest per write: ten
  subtests. So a failure is injected after the other write of the pair has
  succeeded, whichever order the implementation uses. A failure is
  injected with a test-only trigger on the test database,
  `CREATE TRIGGER f BEFORE <INSERT|UPDATE> ON <table> WHEN NEW.alias = '<alias>' BEGIN SELECT RAISE(ABORT, 'injected'); END;`;
  a trigger that faults a `source` change is always
  `BEFORE UPDATE OF source ON profile_default_seed` with a `WHEN` that names
  the exact transition (`OLD.source = '<from>' AND NEW.source = '<to>'`),
  so an earlier `config_json` update in the same call cannot fire it,
  and every subtest requires the call to return an error and BOTH rows to
  be exactly as they were before the call (compared by reading both tables
  before and after):
  - first offer of a new alias `a` (an INSERT into `profile_default_seed`
    and an INSERT into `profile_seed_pending`): one subtest faults each
    insert; afterwards there is no `profile_default_seed` row and no
    pending row for `a`, and once the trigger is dropped the same call
    enqueues `a` with `source = 'bundled'`;
  - `ReplaceProfileSeed` repairing an invalid pending `rescue` from the
    bundled list (an UPDATE of `profile_seed_pending` and the `source`
    transition `''` to `bundled`): one subtest faults each; the original
    pending payload and `source = ''` survive;
  - the config-replaces-pending-bundled step for `rescue` (an UPDATE of
    `profile_seed_pending` and the `source` transition `bundled` to
    `config`): one subtest faults each; the bundled pending payload and
    `source = 'bundled'` survive;
  - the legacy-stock conversion of a pending `coder` equal to its
    `legacyStock` entry (an UPDATE of `profile_seed_pending` and an UPDATE
    of `profile_default_seed.source`), once to the current bundled
    candidate (no config `coder`) and once to a config override: for each
    target, one subtest faults the pending-row update and one faults the
    `source` transition itself (`''` to `bundled`, or `''` to `config`);
    the legacy pending payload and `source = ''` survive.
- [ ] In the same file add `TestFrozenPendingSeeds`, one subtest each: a
  pending following original with `source = 'config'` is returned; one
  with `source = ''` is returned; one with `source = 'bundled'` and one for
  an alias with no `profile_default_seed` row (a config-only alias) are not
  returned; a pending original with
  `source = 'config'` that is pinned (no `FollowTarget`), for each of the
  models `""`, `sonnet` and `claude-sonnet-4-5-20250929`, is not returned,
  and neither is one that is pinned but has a `FollowTarget` or one that is
  following with no `FollowTarget`; an alias with no pending row is not
  returned, whether or not a profile is stored for it.
- [ ] In the same file add `TestEnqueueDefaultSeedsFirstConfigCandidateWins`,
  one subtest each, with two config candidates for alias `a` that differ
  (first `x`, then `y`): on first offer the pending row is `x`; and a
  pending `bundled` row for `a` is replaced by `x`, not `y`.
- [ ] In the same file add `TestReplaceProfileSeedRecordsSource`, one subtest
  each, each starting with an invalid pending `rescue` original and
  `rescue` recorded through `EnqueueDefaultSeeds`: with no config
  candidate for `rescue` (`config_json` NULL), `ReplaceProfileSeed` with
  `rescue`'s `BundledDefaults()` entry rewrites the row and sets
  `source = 'bundled'`, and a later `EnqueueDefaultSeeds` whose
  `configCandidates` has `rescue` replaces the pending row with the config
  candidate (`source = 'config'`); with a config candidate for `rescue`
  that is IDENTICAL to the bundled entry, `ReplaceProfileSeed` with it sets
  `source = 'config'`, and a later `EnqueueDefaultSeeds` with a different
  config `rescue` does not rewrite the row; for an alias with no
  `profile_default_seed` row the row is rewritten and no
  `profile_default_seed` row is created. Also, in
  `TestEnqueueDefaultSeeds`, a call sets `config_json` for an alias the
  config defines and resets it to NULL on a later call whose config does
  not define it.
- [ ] In the same file add `TestPendingProfileSeedSkipsRecordedAliases`: on a
  store with no marker and no profiles, with alias `a` recorded in
  `profile_default_seed` and `b` not, `PendingProfileSeed(ctx, [a, b])`
  returns only `b`, writes the marker, and leaves no row for `a`. A second
  case: with the marker already set, the call adds nothing (today's
  behaviour, unchanged). A third: on a store with no marker and no
  profiles, with only `a` (recorded) as a candidate, the call adds no row
  and leaves `profile_seed_state` empty; a later call with `[a, c]` (`c`
  unrecorded) then snapshots `c` and writes the marker. A fourth: with no
  marker, a stored profile and only recorded candidates, the marker is
  written (the stored-profile guard, unchanged). A fifth, a mixed queue:
  on a store with no marker and no profiles, `EnqueueDefaultSeeds` enqueues
  bundled `x` and `y`; `PendingProfileSeed(ctx, [x, y, c, d])` (`c` and
  `d` unrecorded) snapshots `c` and `d` at positions after `y`'s; after
  closing and reopening the database, `PendingProfileSeed(ctx, nil)`
  returns `x`, `y`, `c`, `d` in that order with distinct positions.
- [ ] In the same file add `TestDeleteClearsPendingSeed`: with a pending row
  for an alias recorded in `profile_default_seed`, creating then deleting
  (`DeleteExpected`) that profile leaves `PendingProfileSeed` with no row
  for it; with a pending row for a config-only alias (no
  `profile_default_seed` row), creating then deleting that profile leaves
  the pending row in place.
- [ ] In the same file add `TestMigration042BackfillsLegacyDefaults`. Build
  the old schema the way `TestAnnouncementMigrationPreservesExistingEvents`
  (`adapter/sqlite/model_announcement_repo_test.go`) does: create
  `schema_migrations`, apply every `migrationsFS` up file with version up to
  41 and record it. Insert the marker, profiles for only some legacy
  aliases, and a profile with a non-legacy alias (`custom`), then call
  `RunMigrations`. It records exactly those legacy aliases with
  `source = ''` (not the missing legacy ones, not `custom`, not `rescue` or
  `toil`). A second database without the marker but with a profile for a
  legacy alias (`coder`) records none, so the test fails if either the alias
  filter or the marker guard is missing.
- [ ] Run `go test ./adapter/sqlite/ -run 'EnqueueDefaultSeeds|PendingProfileSeedSkips|DeleteClearsPendingSeed|Migration042|ReplaceProfileSeedRecordsSource|DefaultSeedWritesAreAtomic|FrozenPendingSeeds' -count=1`
  and confirm each fails (compile failure or missing table).
- [ ] Add migration `042_profile_default_seed` (up creates the table and the
  trigger and does the marker-gated backfill in the contract, down drops the
  trigger and the table), following `adapter/sqlite/migrations/README.md`.
- [ ] Add the `DefaultSeedEnqueuer` port to `domain/provider/profile_store.go`.
  In `adapter/sqlite/profile_seed.go` implement `EnqueueDefaultSeeds`
  (including the config-replaces-pending-bundled step) and add the
  `profile_default_seed` filter to `PendingProfileSeed` before its marker
  decision (the stored-profile guard first, then the filter, then the
  marker and snapshot only if a candidate remains), implement `FrozenPendingSeeds` as the contract says (a read of
  `profile_seed_pending` joined to `profile_default_seed`, decoding each
  original and keeping the well-formed following ones whose `source` is
  `config` or `''`), and in the same file make `ReplaceProfileSeed` set
  `profile_default_seed.source` in its transaction as the contract says.
  Run `go test ./adapter/sqlite/ ./domain/provider/ -count=1`.

## Task 3: Defaults come from the bundled list at startup (root test)

Config removal and startup wiring land together, so the root test's gate is
reachable within this task.

- [ ] Add the fixtures the root test needs, in
  `cmd/arbitron/bundled_default_profiles_test.go` unless noted. They change
  no production code.
  - `shippedCatalog` (`cmd/arbitron/shipped_default_profiles_test.go`) gains
    optional `ticks chan time.Time` and `intervals chan time.Duration`
    fields. When `ticks` is set, `deps()` sets `ModelDependencies.NewTicker`
    the way `buildLifecycleRootWithDependencies` does, so a test drives the
    refresh loop with the existing `rootTicker`, `rootTick` and
    `rootReports` helpers (`cmd/arbitron/model_profiles_e2e_test.go`).
    It also gains an optional `withoutSonnet bool` field, read under its
    mutex like `down`: while it is set and the catalog is up, the fetch
    serves `shippedDefaultsCatalog` with every Sonnet-tier model removed, so
    a profile following `anthropic`/`sonnet` cannot be prepared while one
    following `anthropic`/`opus` can. Existing callers leave all three unset
    and are unchanged.
  - `keyFreeConfigRoot(t) (configPath string)`: the same as
    `generatedConfigRoot` (`cmd/arbitron/generated_config_boot_test.go`),
    except that it sets `ARBITRON_MASTER_KEY` to the empty string, so no
    key is written into the test and none comes from the environment. A
    boot with no connections needs no key
    (`adaptcrypto.RequireMasterKeyIfConnections`). `generatedConfigRoot` and
    its existing callers are unchanged. No boot in this slice uses
    `generatedConfigRoot` or `bootShippedDefaults`, whose hard-coded key is
    in the real key format.
  - `ephemeralMasterKey(t)`: sets `ARBITRON_MASTER_KEY` to the base64
    encoding of 32 bytes read from `crypto/rand` at test run time, for the
    one boot that stores a connection, which the startup check requires a
    key for. The key is never written into the source.
  - `prepareRootDB(t, configYAML string, legacy bool, seed func(*testing.T, *sql.DB)) (configPath string)`:
    calls `keyFreeConfigRoot`; writes `configYAML` to the config path, or,
    when it is empty, lets `adapterconfig.Load` generate the fresh-install
    file; opens the file-backed database at `arbitron.db` beside the config
    (the path `keyFreeConfigRoot` sets) with `adaptsqlite.Open` and runs
    `adaptsqlite.RunMigrations`. When `legacy` is set it then returns the
    database to migration 041: it requires that 42 is the highest version in
    `schema_migrations` (so a later migration forces a review of this
    fixture), executes
    `adapter/sqlite/migrations/042_profile_default_seed.down.sql` read from
    disk, and deletes version 42 from `schema_migrations`. It then runs
    `seed` (when it is not nil) on that database (raw SQL for the marker and
    `profile_seed_pending` rows, `adaptsqlite.NewProfileRepo(db).Create`
    and `UpdateExpected` for profiles, which touch no 042 object) and closes
    it.
  - `bootRootAt(t, configPath string, catalog *shippedCatalog) *domainStack`:
    `t.Setenv("ARBITRON_SAMPLES_SEED", "false")`, `useFakeClaude(t)` (so a
    prepared-database boot proves model usability without a host `claude`
    binary or login, as `bootShippedDefaults` does), then
    `initDomainWithModelDependencies(ctx, configPath, catalog.deps())`,
    cleanup `Close`, `Start`. Used to boot a prepared root and to restart
    any root on the same config and database (close the previous stack
    first).
- [ ] Add the root test `cmd/arbitron:TestBundledDefaultProfiles_Root` in
  `cmd/arbitron/bundled_default_profiles_test.go` (add catalog models to
  `shippedDefaultsCatalog` only if a tier needs one; `toil` needs the haiku
  model it already has), with subtests:
  - fresh: the subtest body itself, not a helper (the wiring gate reads only
    the root test's body and does not follow helper calls), does what
    `bootShippedDefaults` does, but key-free: `configPath := keyFreeConfigRoot(t)`,
    `adapterconfig.Load(configPath)` (the fresh-install file),
    `t.Setenv("ARBITRON_SAMPLES_SEED", "false")`, `useFakeClaude(t)`, and
    then calls
    `initDomainWithModelDependencies(ctx, configPath, (&shippedCatalog{}).deps())`
    directly, registers its `Close` as cleanup and calls `Start`. The started
    stack stores every `BundledDefaults()` alias as a
    following profile resolved to the newest eligible base model of its tier
    (for opus, `claude-opus-5-5`, not the later-released
    `claude-opus-5-5-fast` variant the fixture also lists), with the
    stored effort and context fixed in the test as literals, not read back
    from `BundledDefaults()`: SQLite stores an empty effort as
    `provider.EffortDefault` and an empty context as
    `provider.ContextDefault`, so the expected stored effort is
    `provider.EffortHigh` for `interviewer` and `planner`,
    `provider.EffortMedium` for `rescue`, and `provider.EffortDefault` for
    the other six aliases, and every stored context is
    `provider.ContextDefault` (the bundled-list test keeps its own
    expectation of an empty effort for those six); nothing is left pending; every alias is in
    `profile_default_seed`.
  - marker-free, already recorded: `prepareRootDB` with `legacy` false,
    `seed` recording every `BundledDefaults()` alias in
    `profile_default_seed` (no marker, no profiles), and a config defining
    one config-only following alias `extra` (chat, `anthropic`/`sonnet`)
    and a config `rescue` (as in the config-`rescue` case), an alias that is
    already recorded. After `bootRootAt`, no bundled alias, `rescue`
    included, is stored or in `profile_seed_pending`, the marker exists, and
    `extra` is stored the same way the fresh case stores its defaults:
    through startup, the one-time snapshot takes `extra` and skips every
    recorded alias, though the config and bundled candidates for those
    aliases reach it (none of them has a pending row, so none is protected).
  - upgrade (decision 0073): `prepareRootDB` with `legacy` true, `seed`
    writing the marker and profiles for every legacy alias except
    `assessor` (deleted before this release). Before booting, the test
    reads the database and requires no `profile_default_seed` table and no
    pending rows. After `bootRootAt` the root gains `rescue`, `toil` and
    `assessor`, its other profiles are unchanged (model and revision), and
    after `assessor` is deleted through `ds.profileSvc.Delete` a restart
    does not recreate it.
  - upgrade with a config `rescue`: as above, with a `config.yaml` that
    defines `rescue` (agent, `claude-code`, following `anthropic`/`sonnet`,
    tools Read, Grep): the root gains the config's `rescue`, not the
    bundled one.
  - fresh with a config `rescue`: the same `config.yaml` on a fresh root
    (`prepareRootDB` with `legacy` false and a nil `seed`, then
    `bootRootAt`) seeds the config's `rescue`, not the bundled one.
  - a bundled default deleted through `ds.profileSvc.Delete` is not
    recreated by a restart.
  - admin profile kept: `prepareRootDB` with `legacy` true and `seed`
    creating a pinned `rescue` (with an effort) and updating it once
    (revision 2) before this release: after `bootRootAt` it keeps its model,
    effort and revision.
  - repair keeps config precedence: `prepareRootDB` with `legacy` true,
    `seed` writing the marker and an invalid pending `rescue` original
    (empty model, pinned), and a `config.yaml` with a valid `rescue`
    distinct from the bundled one and pinned to `claude-sonnet-5-5` (a
    pinned candidate is prepared at startup, which seeds with
    `WithoutSeedDiscovery`): the boot repairs it from the config's, stores
    it, and its `profile_default_seed.source` is `config`.
  - repair from the bundled list, profile write fails, then a config
    override. Startup seeds with `WithoutSeedDiscovery`, so a following
    candidate's repair happens in the scheduled refresh, not in `Start`.
    `prepareRootDB` with `legacy` true and no config `rescue`; `seed` writes
    the marker, an invalid pending `rescue` original (empty model, pinned),
    and a test-only trigger
    `CREATE TRIGGER fault_rescue BEFORE INSERT ON profiles WHEN NEW.alias = 'rescue' BEGIN SELECT RAISE(ABORT, 'injected fault'); END;`.
    `bootRootAt` with a `shippedCatalog` that is up and has ticks;
    `rootTicker`, `rootTick`, `rootReports` for the tick, then the test
    waits (`require.Eventually`, up to 10 seconds) until the pending
    `rescue` row is the bundled candidate (`anthropic`/`opus`, effort
    medium) with `profile_default_seed.source = 'bundled'`, and requires
    that `rescue` is not stored (the injected fault refused the insert). It
    closes the stack, drops the trigger (raw SQL), appends the config
    `rescue` block (as in the config-`rescue` case) to `config.yaml` and
    restarts with `bootRootAt` (catalog up, ticks); after `rootTicker`,
    `rootTick` and `rootReports` it waits (`require.Eventually`, up to 10
    seconds) until `rescue` is stored and not pending, then asserts it is
    the config's (following `anthropic`/`sonnet` with the config's tools).
  - upgrade with a frozen stock `coder` and a new override: `prepareRootDB`
    with `legacy` true; `seed` writes the marker and a valid pending
    `coder` original built in the test from fixed literal values, the old
    loader default independent of `LegacyStockProfiles()`:
    `domainconfig.ProfileConfig{Alias: "coder", Kind: "agent", Backend: "claude-code", SelectionMode: "following", FollowTarget: {Provider: "anthropic", Tier: "opus"}, AllowedTools: ["Read", "Write", "Edit", "Grep", "Glob", "Bash"]}`
    mapped by `ProfilesFromConfig` (field names as in `domainconfig`), with
    no `coder` profile; the
    `config.yaml` defines a distinct `coder` (agent, `claude-code`,
    following `anthropic`/`sonnet`, tools Read, Grep). After `bootRootAt`
    with the catalog up and ticks, `rootTicker`, `rootTick` and
    `rootReports`, the test waits (`require.Eventually`, up to 10 seconds)
    until `coder` is stored and not pending, then asserts it is the
    config's (`claude-sonnet-5-5`, tools Read, Grep), not the stock Opus
    one. A second case with the same frozen stock `coder` and no config
    `coder` stores the bundled `coder` (`claude-sonnet-5-5`, the bundled
    tools), per decision 0124.
  - a config seed survives an outage: first boot with a `config.yaml` that
    defines `rescue` (as in the config-`rescue` case) and a `shippedCatalog`
    that is down and has ticks; the pending `rescue` is the config's with
    `source = 'config'`. The test closes the stack, removes the `rescue`
    block from `config.yaml`, and restarts with `bootRootAt`, the catalog
    still down; after `rootTicker`, `rootTick` and `rootReports` the
    pending `rescue` is still the config's (not the bundled Opus one) and
    nothing is stored for it. The catalog then comes back without its
    Sonnet tier (`down` false, `withoutSonnet` true): the config `rescue`
    cannot be prepared and the bundled Opus `rescue` could be. `rootTick`,
    `rootReports`, and the test waits (`require.Eventually`, up to 10
    seconds) until the bundled `planner` (an Opus-tier alias pending since
    the first boot) is stored and not pending, which shows the seed retry
    for that tick has run. It then asserts that `rescue` is still pending,
    is the config's, has `profile_default_seed.source = 'config'`, and is
    not stored: startup gave `SeedBatch` no bundled `rescue` candidate to
    repair it with. The catalog then recovers fully (`withoutSonnet`
    false), `rootTick`,
    `rootReports`, and the test waits (`require.Eventually`, up to 10
    seconds) until `rescue` is stored and not pending, then asserts it is
    the config's (following `anthropic`/`sonnet` with the config's tools).
  - a permanently invalid pinned seed is still repaired: `prepareRootDB`
    with `legacy` false and `seed` writing the marker, recording `rescue` in
    `profile_default_seed` with `source = 'config'`, and a pending `rescue`
    original that is pinned (no `FollowTarget`) with `Model` `sonnet`; the
    `config.yaml` defines `rescue` pinned to `claude-sonnet-4-5-20250929`
    with the config-`rescue` case's tools. After `bootRootAt` with the
    catalog up, the test waits (`require.Eventually`, up to 10 seconds)
    until `rescue` is stored and not pending, then asserts it is pinned to
    `claude-sonnet-4-5-20250929`: the invalid original was repaired from the
    config candidate.
  - a fresh boot whose candidates are all recorded leaves the snapshot open:
    first boot with `config.yaml` `profiles: []` and a `shippedCatalog`
    that is down; after `bootRootAt` and `rootTicker`, no profile is stored
    and `profile_seed_state` has no row. The test closes the stack, adds a
    config-only chat profile `extra` pinned to `claude-sonnet-4-5-20250929`
    to `config.yaml`, and restarts with `bootRootAt` and the catalog up; it
    waits (`require.Eventually`, up to 10 seconds) until `extra` is stored
    and asserts it matches the config entry.
  - a corrected config entry repairs a following seed that can never be
    stored, during an outage: the test sets LunaRoute capabilities listing
    `glm-5.3` (`lunaroute_models: glm-5.3: {}`, as
    `lunaroute_chat_wiring_test.go` does), calls `ephemeralMasterKey(t)`
    after `prepareRootDB` and before `bootRootAt`, and stores the route
    metadata of
    a LunaRoute connection `lr` with no credential (the connection row
    only, through the connection store's metadata path or raw SQL; no key,
    nothing credential-shaped), with every outbound provider call stubbed;
    `prepareRootDB` with `legacy` false and `seed` writing the marker
    records `rescue` with `source = 'config'` and a pending `rescue`
    original of kind chat, following `anthropic`/`sonnet` on connection
    `lr`; the `config.yaml` defines `rescue` as a chat profile on `lr`
    pinned to `glm-5.3`. The `shippedCatalog` is down and has ticks. After
    `bootRootAt`, `rootTicker`, `rootTick` and `rootReports`, the test waits
    (`require.Eventually`, up to 10 seconds) until `rescue` is stored and
    not pending, then asserts it is pinned to `glm-5.3` on `lr`: the config
    candidate was not left out, so it repaired the original while the
    catalog was down.
  - a later config edit replaces a pending config seed once it prepares:
    first boot with a `config.yaml` that defines `rescue` (as in the
    config-`rescue` case, following `anthropic`/`sonnet`) and a
    `shippedCatalog` that is down and has ticks; the pending `rescue` is the
    config's. The test closes the stack, changes that `rescue` block to
    follow `anthropic`/`opus`, and restarts with `bootRootAt` and the
    catalog back without its Sonnet tier (`down` false, `withoutSonnet`
    true): the edited config `rescue` can be prepared and the original
    cannot. `rootTicker`, `rootTick`, `rootReports`, and the test waits
    (`require.Eventually`, up to 10 seconds) until `rescue` is stored and
    not pending, then asserts it follows `anthropic`/`opus` with the config's
    tools: the newest config entry wins while the alias is pending.
  - outage, then admin create and delete: `prepareRootDB` with an empty
    config (the fresh-install file), `legacy` false and no `seed`, then
    `bootRootAt` with a `shippedCatalog` that is down and has ticks (the
    key-free equivalent of `bootShippedDefaults`). `rootTicker`, then the test
    requires that `rescue` and `coder` are in `profile_seed_pending` (via
    `pendingSeedOriginals`) and not stored. An admin then creates `rescue`
    through `ds.profileSvc.Create` as a pinned profile (if the service
    cannot create it while the catalog is down, the test uses
    `storeProfileUnchecked` and says why in a comment) and deletes it
    through `ds.profileSvc.Delete`; `rescue` is no longer pending. The
    catalog recovers, `rootTick`, `rootReports` for the tick, and then the
    test waits (`require.Eventually`, up to 10 seconds) until `coder` is
    stored and its `profile_seed_pending` row is gone, because `rootReports`
    can return after the refresh report commits and before
    `refresh.seedPending` finishes. Only then does it assert that `rescue`
    is absent and not pending. After a restart with `bootRootAt`, `rescue` is still absent and
    nothing is pending for it.
  - outage, then a config override (the ruling): first boot as above with
    the catalog down and ticks; the test requires the pending `rescue` to be
    the bundled candidate (`anthropic`/`opus`, effort medium) and closes the
    stack. It appends a `profiles:` block defining `rescue` (as in the
    config-`rescue` case) to the generated `config.yaml` and restarts with
    `bootRootAt`, the catalog still down: the pending `rescue` is now the
    config's and its `profile_default_seed.source` is `config`. The catalog
    recovers, `rootTick`, `rootReports`, and the test waits
    (`require.Eventually`, up to 10 seconds) until `rescue` is stored and its
    pending row is gone before asserting: `rescue` is stored following
    `anthropic`/`sonnet` on `claude-sonnet-5-5` with the config's tools, and
    nothing is pending for it.
  Run `go test ./cmd/arbitron/ -run TestBundledDefaultProfiles_Root -count=1`
  and confirm it fails.
- [ ] Add to `adapter/config/loader_test.go` a test that the shipped config
  defaults and the fresh-install config template define no profiles. Confirm
  it fails.
- [ ] Remove the `profiles` entries from the config defaults and from the
  fresh-install config template in `adapter/config/loader.go`; replace the
  template's profile block with a short comment: defaults are bundled and
  created once by alias at startup, an alias defined here overrides the
  bundled one, and a deleted default stays deleted. Replace the template's
  comment about agent tool allowlists with exactly these lines and no other
  wording: `# allowedtools: each bundled profile lists the tools it is meant`,
  `# to use. How tool permissions are enforced, and what`,
  `# llm.skippermissions controls, is described in docs/install/security.md.`
  Decision 0151 (DR-072 2A): this slice makes no claim about tool approvals, the
  permission bypass or enforcement anywhere, and does not change the
  `llm.skippermissions` comment, `docs/install/security.md`, the permission
  text in `docs/install/README.md`, or `install.sh`; the slice that carries
  DR-072 owns them (decision 0151). A review note asking for permission wording is
  answered by citing this item, not by editing those texts.
- [ ] Keep the removed loader default profiles as
  `LegacyStockProfiles()` in `adapter/config/loader.go` (a fresh slice each
  call; the seven legacy aliases with the values they had before this
  slice, `coder` following `anthropic`/`opus`) with a comment that they are
  only used to classify pending rows journaled before this release, and add
  `TestLegacyStockProfiles` to `adapter/config/loader_test.go` asserting
  the seven aliases and `coder`'s pre-0124 tier.
- [ ] In `ds.startWork` (`cmd/arbitron/main.go`), before `SeedProfiles`, call
  `EnqueueDefaultSeeds(ctx, provider.BundledDefaults(), domainProfiles, ProfilesFromConfig(adapterconfig.LegacyStockProfiles()))`
  (`domainProfiles` = `ProfilesFromConfig(cfg.Profiles)`), then
  `FrozenPendingSeeds(ctx)`, and
  pass the one config-first candidate list
  from the contract (config profiles, then the bundled entries, without the
  bundled entry of a protected alias) to `SeedProfiles` at startup
  and in `refresh.seedPending`, so a pending bundled seed is prepared and
  repaired like a config one. Log the enqueued (and replaced) aliases at
  info. A failure returns `seeding profiles: ...` as today. Run
  `go test ./cmd/arbitron/ -run TestBundledDefaultProfiles_Root -count=1`
  and confirm it passes.
- [ ] Move the existing coverage of the shipped defaults to the bundled list,
  keeping each assertion's intent (no test is deleted or skipped):
  - `cmd/arbitron/shipped_default_profiles_test.go`
    (`TestShippedDefaultProfilesSeedOnFirstBoot`,
    `TestShippedDefaultProfilesDeferWhenCatalogDown`): read the expected
    aliases from `provider.BundledDefaults()`, not `ds.cfg.Profiles`, and
    keep `shippedDefaultsWant` as an independent fixed expectation of the
    model each alias resolves to on `shippedDefaultsCatalog`, updated for
    all nine aliases: `default-chat`, `default-agent`, `assessor` and
    `reviewer` on `claude-sonnet-5-5`; `interviewer`, `planner` and `rescue`
    on `claude-opus-5-5`; `coder` on `claude-sonnet-5-5`; `toil` on
    `claude-haiku-4-5`. The test still fails on an alias missing from either
    side, so the gate keeps checking real model resolution against the
    catalog fixture; the CLI argv assertions for the sonnet and opus picks
    stay;
  - `adapter/provider/interactive_stream_selector_test.go`
    (`TestFA18_SampleProfileDispatchThroughBothArms`): it builds its
    resolver from the loader's shipped profiles
    (`adapterconfig.ProfilesFromConfig(cfg.Profiles)` after `Load` with no
    `config.yaml`), which this slice removes, so `planner` and `coder` would
    no longer resolve. Build the resolver's profiles from
    `provider.BundledDefaults()` instead, keeping its codex-backed binding,
    its agent factory and every interactive stream assertion (`planner` and
    `coder` resolve to `*claudecli.AgentAdapter` and the claude stream
    sentinel, both arms route codex). Run
    `go test ./adapter/provider/ -run TestFA18_SampleProfileDispatchThroughBothArms -count=1`;
    it passes;
  - `adapter/config/profiles_test.go`: the following-default assertions move
    to a config fixture that defines those profiles explicitly, so the
    loader's handling of following profiles stays covered;
  - `adapter/config/loader_test.go`: the kind, tool and backend checks of the
    default profiles move to `provider.BundledDefaults()` (or to the explicit
    fixture, for loader behaviour);
  - `adapter/config/sample_validation_test.go`: resolve the samples' profiles
    against the bundled list plus any explicit config, not config defaults;
  - `cmd/arbitron/generated_config_boot_test.go`
    (`TestGeneratedDefaultConfigBootsAndRepairsPendingSeedRoot`): its "old
    boot" runs today's code, which from this slice on includes the enqueuer,
    so it no longer reproduces the legacy journal. Replace it with
    `prepareRootDB` (`legacy` true, `configYAML` empty so the boot uses the
    generated config): `seed` writes the marker, `coder` and `planner` as
    profiles (as the old boot completed them) and the five empty-model
    originals of `previousGeneratedProfiles`, mapped by
    `ProfilesFromConfig`, as `profile_seed_pending` rows. Before booting, the
    test requires exactly those five pending rows and no
    `profile_default_seed` table, so they are frozen before the new
    enqueuer runs. The rest stays: the generated config has no profile
    block, `default-chat` is repaired from the bundled list onto
    `claude-sonnet-5-5`, `coder` and `planner` stay as the database has
    them, and no seed stays pending;
  - `cmd/arbitron/shipped_default_profiles_test.go`: its exact list of pending
    aliases is `BundledDefaults()`'s;
  - the lifecycle root (`buildLifecycleRootWithDependencies` in
    `cmd/arbitron/model_profiles_lifecycle_test.go`), whose catalog serves no
    Anthropic models: after `initDomainWithModelDependencies` and before any
    caller starts it, record every `BundledDefaults()` alias in
    `profile_default_seed` (raw SQL on `ds.db`), so the fixtures take the
    real "already offered" path. Its database has no marker, so this relies
    on the snapshot filter of Task 2: the snapshot takes only `worker` and
    `other`. Their own assertions stay as they are, among them
    `TestPendingFollowingSeedRetriedByScheduledCycleRoot` and
    `TestPendingFollowingSeedRetriesDespitePublicationFailureRoot` (exactly
    two pending rows while discovery is down, then none), the discovery,
    announcement and startup seam tests built on that helper, and their fetch
    counts.
- [ ] Run `go test ./adapter/config/ ./adapter/sqlite/ ./adapter/provider/ ./domain/provider/ ./cmd/arbitron/ -count=1`.

## Task 4: Docs

- [ ] In `docs/install/README.md`, add or update a "Default profiles" section:
  the bundled aliases and what each is for, that they follow Anthropic tiers
  and, on the stock configuration (`llm.defaultagentbackend: claude-code`),
  all run on the Claude Code login, while on a deployment that sets another
  backend `default-agent`, `interviewer` and `reviewer` follow that setting
  and `coder`, `planner`, `rescue` and `toil` stay on Claude Code, that each is created once by alias (an existing or
  config-defined alias wins, a deleted one stays deleted), and that the
  second model family's defaults, `judge` among them, come in a later release.
  Describe each profile's tool list as the tools it is meant to use, and make
  no claim about tool approvals or enforcement (decision 0151).
  Say what an upgrade does (decision 0073): a legacy default deleted before
  this release is offered once at the first boot of this release, and deleting
  it again is permanent. Include the 0068 role-to-alias table. Cite decisions
  0068-0071 and 0073 by number.
- [ ] In `docs/install/upgrading.md`, add a section
  `### Default profiles are bundled (bundled default profiles release)`
  directly before the latest-model profiles release section, and leave that
  section's text unchanged: the bundled defaults are offered once per alias
  at the first boot of this release, an alias defined in `config.yaml` wins
  over the bundled default while that alias is still pending, and a deleted
  default stays deleted (link `docs/install/README.md`'s "Default profiles").
  State decision 0129's upgrade exception in plain words: a pending default
  left by an earlier release that exactly matches one of the seven stock
  defaults the release just before this one shipped (`default-chat`,
  `default-agent`, `assessor`, `interviewer`, `planner`, `reviewer`,
  `coder`, as they were in that release's built-in defaults), for an alias
  with no stored profile, counts as stock, so it is replaced by the current
  `config.yaml` entry for that alias or, if there is none, by the bundled
  default. The comparison is only against that one release's defaults: a
  pending default left by an even older release whose values differ from
  them, like any other pending default left by an earlier release, counts
  as your own `config.yaml` choice. At boot, before
  anything is prepared, a pending bundled default is replaced by the
  `config.yaml` entry for its alias, if there is one, straight away. A
  pending default that is your own choice and follows a tier is never
  replaced by the bundled default, even during an outage. Those two
  boot-time steps (the stock conversion and the override of a pending
  bundled default) happen whether or not anything can be prepared. Apart
  from them, when the server prepares pending defaults (at a boot or a
  retry), any pending default, including one of your own that follows a
  tier, is replaced by a different current `config.yaml` entry for its
  alias only when it cannot itself be prepared (for example during an outage, or
  because it can never be stored) and that entry can. A pending bundled
  default, or one of your own that is pinned or malformed, is replaced by
  the bundled default under the same condition only when there is no
  `config.yaml` entry for its alias. One that is your own
  choice, follows a tier, can never be stored and has no `config.yaml`
  entry any more stays pending until an admin replaces it.
- [ ] Run `gofmt -l domain adapter cmd` and `go vet ./domain/provider/ ./adapter/sqlite/ ./adapter/config/ ./cmd/arbitron/`.
