package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	adapterconfig "github.com/arbitron/arbitron/adapter/config"
	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	domainconfig "github.com/arbitron/arbitron/domain/config"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// keyFreeConfigRoot is generatedConfigRoot without a master key: no key is
// written into the test and none comes from the environment. A boot with no
// connections needs no key (adaptcrypto.RequireMasterKeyIfConnections).
func keyFreeConfigRoot(t *testing.T) (configPath string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ARBITRON_MASTER_KEY", "")
	t.Setenv("ANTHROPIC_API_KEY", "")
	root := t.TempDir()
	ws := filepath.Join(root, "workspaces")
	require.NoError(t, os.MkdirAll(ws, 0o700))
	t.Setenv("ARBITRON_DATABASE_PATH", filepath.Join(root, "arbitron.db"))
	t.Setenv("ARBITRON_WORKSPACE_PATH", ws)
	t.Setenv("ARBITRON_LOGGING_FILE", filepath.Join(root, "arbitron.log"))
	return filepath.Join(root, "config.yaml")
}

// ephemeralMasterKey sets ARBITRON_MASTER_KEY to the base64 encoding of 32
// random bytes read at test run time, for the one boot that stores a
// connection, which the startup check requires a key for. The key is never
// written into the source.
func ephemeralMasterKey(t *testing.T) {
	t.Helper()
	raw := make([]byte, 32)
	_, err := rand.Read(raw)
	require.NoError(t, err)
	t.Setenv("ARBITRON_MASTER_KEY", base64.StdEncoding.EncodeToString(raw))
}

// prepareRootDB lays out a key-free install root and prepares its database
// before the first boot of this release. When configYAML is not empty it is
// written to the config path; otherwise adapterconfig.Load generates the
// fresh-install file. The file-backed database beside the config is opened
// with adaptsqlite.Open and migrated. When legacy is set the database is then
// returned to migration 041, the schema the release before this one shipped:
// 42 must be the highest recorded version (so a later migration forces a
// review of this fixture), the 042 down file runs and version 42 is deleted.
// seed, when not nil, runs on that database (raw SQL for the marker and
// profile_seed_pending rows, the profile repo for profiles) before it closes.
func prepareRootDB(t *testing.T, configYAML string, legacy bool, seed func(*testing.T, *sql.DB)) (configPath string) {
	t.Helper()
	configPath = keyFreeConfigRoot(t)
	if configYAML != "" {
		require.NoError(t, os.WriteFile(configPath, []byte(configYAML), 0600))
	} else {
		_, err := adapterconfig.Load(configPath)
		require.NoError(t, err)
		require.FileExists(t, configPath, "a fresh install writes the shipped default config")
	}
	db, err := adaptsqlite.Open(os.Getenv("ARBITRON_DATABASE_PATH"))
	require.NoError(t, err)
	require.NoError(t, adaptsqlite.RunMigrations(db))
	if legacy {
		var highest int
		require.NoError(t, db.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&highest))
		require.Equal(t, 42, highest, "this fixture rolls the database back to migration 041; a later migration needs a review of it")
		down, err := os.ReadFile(filepath.Join("..", "..", "adapter", "sqlite", "migrations", "042_profile_default_seed.down.sql"))
		require.NoError(t, err)
		_, err = db.Exec(string(down))
		require.NoError(t, err)
		_, err = db.Exec(`DELETE FROM schema_migrations WHERE version = 42`)
		require.NoError(t, err)
	}
	if seed != nil {
		seed(t, db)
	}
	require.NoError(t, db.Close())
	return configPath
}

// bootRootAt boots the real composition root on the given config file and
// database with only the install paths, the claude binary and the catalog
// transport replaced, and starts it. It is used to boot a prepared root and
// to restart any root on the same config and database (close the previous
// stack first).
// bundledRootTick delivers one scheduled-cycle tick. The root loop runs its
// start-up cycle before it reads the ticker, and under the race detector that
// cycle outlasts the shared rootTick helper's two-second wait.
func bundledRootTick(t *testing.T, ticks chan time.Time) {
	t.Helper()
	select {
	case ticks <- time.Now():
	case <-time.After(30 * time.Second):
		t.Fatal("root ticker not consumed")
	}
}

func bootRootAt(t *testing.T, configPath string, catalog *shippedCatalog) *domainStack {
	t.Helper()
	t.Setenv("ARBITRON_SAMPLES_SEED", "false")
	useFakeClaude(t)
	ds, err := initDomainWithModelDependencies(context.Background(), configPath, catalog.deps())
	require.NoError(t, err)
	t.Cleanup(func() { ds.Close(context.Background()) })
	require.NoError(t, ds.Start(context.Background()))
	return ds
}

// recordDefaultSeeds records every alias in profile_default_seed with the
// given source, offered before this boot.
func recordDefaultSeeds(t *testing.T, db *sql.DB, source string, aliases ...string) {
	t.Helper()
	for _, alias := range aliases {
		_, err := db.Exec(`INSERT INTO profile_default_seed (alias, offered_at, source, config_json) VALUES (?, ?, ?, NULL)`,
			alias, time.Now().UTC().Format(time.RFC3339), source)
		require.NoError(t, err)
	}
}

// pendingSeedRow reads one alias's pending seed JSON, or "" when the alias has
// no pending row.
func pendingSeedRow(t *testing.T, db *sql.DB, alias string) string {
	t.Helper()
	var body sql.NullString
	err := db.QueryRow(`SELECT profile_json FROM profile_seed_pending WHERE alias = ?`, alias).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return ""
	}
	require.NoError(t, err)
	if !body.Valid {
		return ""
	}
	return body.String
}

// defaultSeedSource reads the alias's profile_default_seed source, or "" when
// the alias has no record row.
func defaultSeedSource(t *testing.T, db *sql.DB, alias string) string {
	t.Helper()
	var source sql.NullString
	err := db.QueryRow(`SELECT source FROM profile_default_seed WHERE alias = ?`, alias).Scan(&source)
	if errors.Is(err, sql.ErrNoRows) {
		return ""
	}
	require.NoError(t, err)
	if !source.Valid {
		return ""
	}
	return source.String
}

// configRescueProfiles is the config-`rescue` case: an agent on claude-code
// following the Anthropic sonnet tier with tools Read and Grep, distinct from
// the bundled rescue (opus, medium effort, full tools).
const configRescueProfiles = `profiles:
  - alias: "rescue"
    kind: "agent"
    backend: "claude-code"
    selection_mode: "following"
    follow_target: { provider: "anthropic", tier: "sonnet" }
    allowedtools: ["Read", "Grep"]
`

// configRescuePinnedProfiles is a valid config rescue pinned to a fixed model.
const configRescuePinnedProfiles = `profiles:
  - alias: "rescue"
    kind: "agent"
    backend: "claude-code"
    model: "claude-sonnet-4-5-20250929"
    allowedtools: ["Read", "Grep"]
`

// bundledWantModel is the model each bundled default follows to on
// shippedDefaultsCatalog: the newest eligible base model of its tier (for
// opus, claude-opus-5-5, not the later fast variant).
var bundledWantModel = map[string]string{
	"default-chat":  "claude-sonnet-5-5",
	"default-agent": "claude-sonnet-5-5",
	"assessor":      "claude-sonnet-5-5",
	"interviewer":   "claude-opus-5-5",
	"planner":       "claude-opus-5-5",
	"reviewer":      "claude-sonnet-5-5",
	"coder":         "claude-sonnet-5-5",
	"rescue":        "claude-opus-5-5",
	"toil":          "claude-haiku-4-5",
}

// bundledWantEffort is the stored effort of each bundled default: SQLite
// stores an empty effort as provider.EffortDefault.
var bundledWantEffort = map[string]provider.Effort{
	"default-chat":  provider.EffortDefault,
	"default-agent": provider.EffortDefault,
	"assessor":      provider.EffortDefault,
	"interviewer":   provider.EffortHigh,
	"planner":       provider.EffortHigh,
	"reviewer":      provider.EffortDefault,
	"coder":         provider.EffortDefault,
	"rescue":        provider.EffortMedium,
	"toil":          provider.EffortDefault,
}

func bundledAliases() []string {
	var out []string
	for _, p := range provider.BundledDefaults() {
		out = append(out, p.Alias)
	}
	return out
}

func pendingProfile(t *testing.T, ds *domainStack, alias string) (provider.Profile, bool) {
	t.Helper()
	raw := pendingSeedRow(t, ds.db, alias)
	if raw == "" {
		return provider.Profile{}, false
	}
	var p provider.Profile
	require.NoError(t, json.Unmarshal([]byte(raw), &p))
	return p, true
}

func notStoredAndNotPending(t *testing.T, ds *domainStack, alias string) {
	t.Helper()
	repo := adaptsqlite.NewProfileRepo(ds.db)
	_, err := repo.Get(context.Background(), alias)
	assert.ErrorIs(t, err, provider.ErrProfileNotFound, "%s must not be stored", alias)
	_, pending := pendingProfile(t, ds, alias)
	assert.False(t, pending, "%s must not be pending", alias)
}

func markerCount(t *testing.T, ds *domainStack) int {
	t.Helper()
	var n int
	require.NoError(t, ds.db.QueryRow(`SELECT COUNT(*) FROM profile_seed_state`).Scan(&n))
	return n
}

func storedProfile(t *testing.T, ds *domainStack, alias string) provider.Profile {
	t.Helper()
	stored, err := adaptsqlite.NewProfileRepo(ds.db).Get(context.Background(), alias)
	require.NoError(t, err, "%s must be stored", alias)
	return stored
}

// insertPendingSeed journals a pending original with raw SQL, as an earlier
// release's PendingProfileSeed did.
func insertPendingSeed(t *testing.T, db *sql.DB, p provider.Profile, position int) {
	t.Helper()
	body, err := json.Marshal(p)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO profile_seed_pending (alias, position, profile_json) VALUES (?, ?, ?)`, p.Alias, position, string(body))
	require.NoError(t, err)
}

func writeMarker(t *testing.T, db *sql.DB) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO profile_seed_state (id) VALUES (1)`)
	require.NoError(t, err)
}

func appendConfigBlock(t *testing.T, configPath, block string) {
	t.Helper()
	raw, err := os.ReadFile(configPath)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(configPath, append(raw, []byte(block)...), 0600))
}

// TestBundledDefaultProfiles_Root drives the real composition root end to end
// for the bundled default profiles: every bundled alias is offered once by
// alias at startup, a config-defined alias wins, and a deleted default stays
// deleted (decisions 0068-0071, 0073, 0124, 0129).
func TestBundledDefaultProfiles_Root(t *testing.T) {
	t.Run("fresh", func(t *testing.T) {
		configPath := keyFreeConfigRoot(t)
		_, err := adapterconfig.Load(configPath)
		require.NoError(t, err)
		t.Setenv("ARBITRON_SAMPLES_SEED", "false")
		useFakeClaude(t)

		ctx := context.Background()
		ds, err := initDomainWithModelDependencies(ctx, configPath, (&shippedCatalog{}).deps())
		require.NoError(t, err)
		t.Cleanup(func() { ds.Close(ctx) })
		require.NoError(t, ds.Start(ctx))

		repo := adaptsqlite.NewProfileRepo(ds.db)
		for _, bundled := range provider.BundledDefaults() {
			stored, err := repo.Get(ctx, bundled.Alias)
			require.NoError(t, err, "bundled default %q must seed on the first boot", bundled.Alias)
			assert.Equal(t, provider.SelectionFollowing, stored.SelectionMode, bundled.Alias)
			assert.Equal(t, bundledWantModel[bundled.Alias], stored.Model,
				"%q follows the newest eligible base model of its tier", bundled.Alias)
			assert.Equal(t, bundledWantEffort[bundled.Alias], stored.Effort, bundled.Alias)
			assert.Equal(t, provider.ContextDefault, stored.ContextWindow, bundled.Alias)
		}
		pending, err := repo.PendingProfileSeed(ctx, nil)
		require.NoError(t, err)
		assert.Empty(t, pending, "no bundled default is left pending after a healthy first boot")

		recorded := map[string]bool{}
		rows, err := ds.db.Query(`SELECT alias FROM profile_default_seed`)
		require.NoError(t, err)
		for rows.Next() {
			var alias string
			require.NoError(t, rows.Scan(&alias))
			recorded[alias] = true
		}
		require.NoError(t, rows.Err())
		require.NoError(t, rows.Close())
		for _, alias := range bundledAliases() {
			assert.True(t, recorded[alias], "every bundled alias must be in profile_default_seed")
		}
	})

	t.Run("marker-free already recorded", func(t *testing.T) {
		configYAML := "samples:\n  seed: false\n" + configRescueProfiles + `  - alias: "extra"
    kind: "chat"
    selection_mode: "following"
    follow_target: { provider: "anthropic", tier: "sonnet" }
`
		configPath := prepareRootDB(t, configYAML, false, func(t *testing.T, db *sql.DB) {
			recordDefaultSeeds(t, db, "", bundledAliases()...)
		})
		ds := bootRootAt(t, configPath, &shippedCatalog{})
		for _, alias := range bundledAliases() {
			notStoredAndNotPending(t, ds, alias)
		}
		assert.Equal(t, 1, markerCount(t, ds), "the one-time snapshot ran for the config-only alias")
		extra := storedProfile(t, ds, "extra")
		assert.Equal(t, provider.ProfileKindChat, extra.Kind)
		assert.Equal(t, provider.SelectionFollowing, extra.SelectionMode)
		assert.Equal(t, "claude-sonnet-5-5", extra.Model, "the snapshot seeded the config-only alias")
	})

	t.Run("upgrade", func(t *testing.T) {
		legacyAliases := []string{"default-chat", "default-agent", "interviewer", "planner", "reviewer", "coder"}
		before := map[string]provider.Profile{}
		configPath := prepareRootDB(t, "", true, func(t *testing.T, db *sql.DB) {
			writeMarker(t, db)
			repo := adaptsqlite.NewProfileRepo(db)
			for _, alias := range legacyAliases {
				p := provider.Profile{
					Alias: alias, Kind: provider.ProfileKindAgent, Backend: "claude-code",
					Model: "claude-sonnet-4-5-20250929", SelectionMode: provider.SelectionPinned,
				}
				if alias == "default-chat" {
					p.Kind = provider.ProfileKindChat
					p.Backend = ""
				}
				require.NoError(t, repo.Create(context.Background(), p))
			}
			for _, alias := range legacyAliases {
				stored, err := repo.Get(context.Background(), alias)
				require.NoError(t, err)
				before[alias] = stored
			}
			var tables int
			require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='profile_default_seed'`).Scan(&tables))
			require.Zero(t, tables, "the pre-release schema has no profile_default_seed table")
			var pending int
			require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM profile_seed_pending`).Scan(&pending))
			require.Zero(t, pending, "the pre-release install has no pending rows")
		})
		ds := bootRootAt(t, configPath, &shippedCatalog{})
		for _, alias := range []string{"rescue", "toil", "assessor"} {
			stored := storedProfile(t, ds, alias)
			assert.Equal(t, provider.SelectionFollowing, stored.SelectionMode, alias)
			assert.Equal(t, bundledWantModel[alias], stored.Model, "%s is offered once at the first boot of this release", alias)
		}
		for _, alias := range legacyAliases {
			stored := storedProfile(t, ds, alias)
			assert.Equal(t, before[alias].Model, stored.Model, "%s keeps its model", alias)
			assert.Equal(t, before[alias].Revision, stored.Revision, "%s keeps its revision", alias)
		}

		// A deleted default stays deleted (decision 0071).
		require.NoError(t, ds.profileSvc.Delete(adminCtxForLocalUser(t, ds), "assessor"))
		ds.Close(context.Background())
		ds = bootRootAt(t, configPath, &shippedCatalog{})
		notStoredAndNotPending(t, ds, "assessor")
	})

	t.Run("upgrade with a config rescue", func(t *testing.T) {
		configPath := prepareRootDB(t, "samples:\n  seed: false\n"+configRescueProfiles, true, func(t *testing.T, db *sql.DB) {
			writeMarker(t, db)
			repo := adaptsqlite.NewProfileRepo(db)
			require.NoError(t, repo.Create(context.Background(), provider.Profile{
				Alias: "coder", Kind: provider.ProfileKindAgent, Backend: "claude-code",
				Model: "claude-sonnet-4-5-20250929", SelectionMode: provider.SelectionPinned,
			}))
		})
		ds := bootRootAt(t, configPath, &shippedCatalog{})
		rescue := storedProfile(t, ds, "rescue")
		assert.Equal(t, provider.SelectionFollowing, rescue.SelectionMode, "the config's rescue is seeded")
		assert.Equal(t, &provider.FollowTarget{Provider: "anthropic", Tier: "sonnet"}, rescue.FollowTarget, "the config's rescue follows sonnet, not the bundled opus")
		assert.Equal(t, provider.EffortDefault, rescue.Effort, "the config's rescue carries no effort, not the bundled medium")
		assert.Equal(t, []string{"Read", "Grep"}, rescue.AllowedTools)
		assert.Equal(t, "claude-sonnet-5-5", rescue.Model)
	})

	t.Run("fresh with a config rescue", func(t *testing.T) {
		configPath := prepareRootDB(t, "samples:\n  seed: false\n"+configRescueProfiles, false, nil)
		ds := bootRootAt(t, configPath, &shippedCatalog{})
		rescue := storedProfile(t, ds, "rescue")
		assert.Equal(t, provider.SelectionFollowing, rescue.SelectionMode)
		assert.Equal(t, &provider.FollowTarget{Provider: "anthropic", Tier: "sonnet"}, rescue.FollowTarget, "the config's rescue wins over the bundled one")
		assert.Equal(t, provider.EffortDefault, rescue.Effort)
		assert.Equal(t, []string{"Read", "Grep"}, rescue.AllowedTools)
		assert.Equal(t, "claude-sonnet-5-5", rescue.Model)
	})

	t.Run("deleted default stays deleted across a restart", func(t *testing.T) {
		configPath := prepareRootDB(t, "", false, nil)
		ds := bootRootAt(t, configPath, &shippedCatalog{})
		require.NoError(t, ds.profileSvc.Delete(adminCtxForLocalUser(t, ds), "rescue"))
		ds.Close(context.Background())
		ds = bootRootAt(t, configPath, &shippedCatalog{})
		notStoredAndNotPending(t, ds, "rescue")
	})

	t.Run("admin profile kept", func(t *testing.T) {
		configPath := prepareRootDB(t, "", true, func(t *testing.T, db *sql.DB) {
			writeMarker(t, db)
			repo := adaptsqlite.NewProfileRepo(db)
			rescue := provider.Profile{
				Alias: "rescue", Kind: provider.ProfileKindAgent, Backend: "claude-code",
				Model: "claude-sonnet-4-5-20250929", SelectionMode: provider.SelectionPinned,
				Effort: provider.EffortHigh, AllowedTools: []string{"Read"},
			}
			require.NoError(t, repo.Create(context.Background(), rescue))
			prior, err := repo.Get(context.Background(), "rescue")
			require.NoError(t, err)
			_, err = repo.UpdateExpected(context.Background(), prior, prior)
			require.NoError(t, err)
		})
		ds := bootRootAt(t, configPath, &shippedCatalog{})
		rescue := storedProfile(t, ds, "rescue")
		assert.Equal(t, "claude-sonnet-4-5-20250929", rescue.Model, "an existing profile is never overwritten")
		assert.Equal(t, provider.EffortHigh, rescue.Effort)
		assert.Equal(t, int64(2), rescue.Revision, "the admin edit's revision survives the boot")
	})

	t.Run("repair keeps config precedence", func(t *testing.T) {
		configPath := prepareRootDB(t, "samples:\n  seed: false\n"+configRescuePinnedProfiles, true, func(t *testing.T, db *sql.DB) {
			writeMarker(t, db)
			insertPendingSeed(t, db, provider.Profile{
				Alias: "rescue", Kind: provider.ProfileKindAgent, Backend: "claude-code",
				SelectionMode: provider.SelectionPinned,
			}, 0)
		})
		ds := bootRootAt(t, configPath, &shippedCatalog{})
		require.Eventually(t, func() bool {
			_, err := adaptsqlite.NewProfileRepo(ds.db).Get(context.Background(), "rescue")
			return err == nil
		}, 10*time.Second, 50*time.Millisecond, "the invalid original is repaired from the config candidate at startup")
		rescue := storedProfile(t, ds, "rescue")
		assert.Equal(t, provider.SelectionPinned, rescue.SelectionMode)
		assert.Equal(t, "claude-sonnet-4-5-20250929", rescue.Model, "the repair adopts the config candidate")
		assert.Equal(t, []string{"Read", "Grep"}, rescue.AllowedTools)
		_, pending := pendingProfile(t, ds, "rescue")
		assert.False(t, pending)
		assert.Equal(t, "config", defaultSeedSource(t, ds.db, "rescue"))
	})

	t.Run("repair from the bundled list, profile write fails, then a config override", func(t *testing.T) {
		configPath := prepareRootDB(t, "", true, func(t *testing.T, db *sql.DB) {
			writeMarker(t, db)
			insertPendingSeed(t, db, provider.Profile{
				Alias: "rescue", Kind: provider.ProfileKindAgent, Backend: "claude-code",
				SelectionMode: provider.SelectionPinned,
			}, 0)
			_, err := db.Exec(`CREATE TRIGGER fault_rescue BEFORE INSERT ON profiles WHEN NEW.alias = 'rescue' BEGIN SELECT RAISE(ABORT, 'injected fault'); END`)
			require.NoError(t, err)
		})
		catalog := &shippedCatalog{ticks: make(chan time.Time), intervals: make(chan time.Duration, 4)}
		ds := bootRootAt(t, configPath, catalog)
		rootTicker(t, catalog.intervals)
		bundledRootTick(t, catalog.ticks)
		rootReports(t, ds, 1)
		require.Eventually(t, func() bool {
			if _, err := adaptsqlite.NewProfileRepo(ds.db).Get(context.Background(), "rescue"); err == nil {
				return false
			}
			p, ok := pendingProfile(t, ds, "rescue")
			return ok && p.FollowTarget != nil && p.FollowTarget.Provider == "anthropic" && p.FollowTarget.Tier == "opus" &&
				p.Effort == provider.EffortMedium && defaultSeedSource(t, ds.db, "rescue") == "bundled"
		}, 10*time.Second, 50*time.Millisecond, "the repair adopts the bundled candidate while the profile write fails")
		p, ok := pendingProfile(t, ds, "rescue")
		require.True(t, ok)
		require.Equal(t, provider.SelectionFollowing, p.SelectionMode)

		ds.Close(context.Background())
		db, err := adaptsqlite.Open(os.Getenv("ARBITRON_DATABASE_PATH"))
		require.NoError(t, err)
		_, err = db.Exec(`DROP TRIGGER fault_rescue`)
		require.NoError(t, err)
		require.NoError(t, db.Close())
		appendConfigBlock(t, configPath, "\n"+configRescueProfiles)

		catalog = &shippedCatalog{ticks: make(chan time.Time), intervals: make(chan time.Duration, 4)}
		ds = bootRootAt(t, configPath, catalog)
		rootTicker(t, catalog.intervals)
		bundledRootTick(t, catalog.ticks)
		rootReports(t, ds, 1)
		require.Eventually(t, func() bool {
			if _, err := adaptsqlite.NewProfileRepo(ds.db).Get(context.Background(), "rescue"); err != nil {
				return false
			}
			_, ok := pendingProfile(t, ds, "rescue")
			return !ok
		}, 10*time.Second, 50*time.Millisecond, "the config override seeds once the write fault is gone")
		rescue := storedProfile(t, ds, "rescue")
		assert.Equal(t, &provider.FollowTarget{Provider: "anthropic", Tier: "sonnet"}, rescue.FollowTarget, "the config's rescue replaced the bundled one")
		assert.Equal(t, []string{"Read", "Grep"}, rescue.AllowedTools)
	})

	t.Run("upgrade with a frozen stock coder and a new override", func(t *testing.T) {
		stockCoder := adapterconfig.ProfilesFromConfig([]domainconfig.ProfileConfig{{
			Alias: "coder", Kind: "agent", Backend: "claude-code", SelectionMode: "following",
			FollowTarget: &domainconfig.FollowTargetConfig{Provider: "anthropic", Tier: "opus"},
			AllowedTools: []string{"Read", "Write", "Edit", "Grep", "Glob", "Bash"},
		}})[0]
		coderConfig := `profiles:
  - alias: "coder"
    kind: "agent"
    backend: "claude-code"
    selection_mode: "following"
    follow_target: { provider: "anthropic", tier: "sonnet" }
    allowedtools: ["Read", "Grep"]
`
		for _, tc := range []struct {
			name   string
			config string
			want   provider.Profile
		}{
			{
				name:   "config override",
				config: "samples:\n  seed: false\n" + coderConfig,
				want: provider.Profile{
					Alias: "coder", Kind: provider.ProfileKindAgent, Backend: "claude-code",
					SelectionMode: provider.SelectionFollowing,
					FollowTarget:  &provider.FollowTarget{Provider: "anthropic", Tier: "sonnet"},
					AllowedTools:  []string{"Read", "Grep"},
				},
			},
			{
				name: "no config coder",
				want: provider.Profile{
					Alias: "coder", Kind: provider.ProfileKindAgent, Backend: "claude-code",
					SelectionMode: provider.SelectionFollowing,
					FollowTarget:  &provider.FollowTarget{Provider: "anthropic", Tier: "sonnet"},
					AllowedTools:  []string{"Read", "Write", "Edit", "Grep", "Glob", "Bash"},
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				configPath := prepareRootDB(t, tc.config, true, func(t *testing.T, db *sql.DB) {
					writeMarker(t, db)
					insertPendingSeed(t, db, stockCoder, 0)
				})
				catalog := &shippedCatalog{ticks: make(chan time.Time), intervals: make(chan time.Duration, 4)}
				ds := bootRootAt(t, configPath, catalog)
				rootTicker(t, catalog.intervals)
				bundledRootTick(t, catalog.ticks)
				rootReports(t, ds, 1)
				require.Eventually(t, func() bool {
					if _, err := adaptsqlite.NewProfileRepo(ds.db).Get(context.Background(), "coder"); err != nil {
						return false
					}
					_, ok := pendingProfile(t, ds, "coder")
					return !ok
				}, 10*time.Second, 50*time.Millisecond, "the converted coder seeds")
				coder := storedProfile(t, ds, "coder")
				want := tc.want
				want.Model = "claude-sonnet-5-5"
				want.Revision = coder.Revision
				want.ContextWindow = provider.ContextDefault
				want.Effort = provider.EffortDefault
				assert.Equal(t, want, coder)
			})
		}
	})

	t.Run("a config seed survives an outage", func(t *testing.T) {
		configPath := prepareRootDB(t, "samples:\n  seed: false\n"+configRescueProfiles, false, nil)
		catalog := &shippedCatalog{down: true, ticks: make(chan time.Time), intervals: make(chan time.Duration, 4)}
		ds := bootRootAt(t, configPath, catalog)
		rootTicker(t, catalog.intervals)
		p, ok := pendingProfile(t, ds, "rescue")
		require.True(t, ok, "rescue is pending through the outage")
		assert.Equal(t, &provider.FollowTarget{Provider: "anthropic", Tier: "sonnet"}, p.FollowTarget, "the config's rescue is journaled")
		assert.Equal(t, "config", defaultSeedSource(t, ds.db, "rescue"))

		// The config entry is removed while the seed is still pending.
		ds.Close(context.Background())
		require.NoError(t, os.WriteFile(configPath, []byte("samples:\n  seed: false\n"), 0600))
		ds = bootRootAt(t, configPath, catalog)
		rootTicker(t, catalog.intervals)
		bundledRootTick(t, catalog.ticks)
		rootReports(t, ds, 1)
		p, ok = pendingProfile(t, ds, "rescue")
		require.True(t, ok, "the config-owned seed stays pending through the outage")
		assert.Equal(t, &provider.FollowTarget{Provider: "anthropic", Tier: "sonnet"}, p.FollowTarget,
			"the bundled default never replaces the user's own pending choice")
		assert.Equal(t, "config", defaultSeedSource(t, ds.db, "rescue"))
		_, err := adaptsqlite.NewProfileRepo(ds.db).Get(context.Background(), "rescue")
		assert.ErrorIs(t, err, provider.ErrProfileNotFound)

		// The catalog returns without its Sonnet tier: only the Opus-tier
		// bundled aliases can be prepared.
		catalog.setUp(false, true)
		bundledRootTick(t, catalog.ticks)
		rootReports(t, ds, 2)
		require.Eventually(t, func() bool {
			if _, err := adaptsqlite.NewProfileRepo(ds.db).Get(context.Background(), "planner"); err != nil {
				return false
			}
			_, ok := pendingProfile(t, ds, "planner")
			return !ok
		}, 10*time.Second, 50*time.Millisecond, "the seed retry for the tick has run")
		p, ok = pendingProfile(t, ds, "rescue")
		require.True(t, ok, "rescue is still pending")
		assert.Equal(t, &provider.FollowTarget{Provider: "anthropic", Tier: "sonnet"}, p.FollowTarget, "the config seed is untouched")
		assert.Equal(t, "config", defaultSeedSource(t, ds.db, "rescue"))
		_, err = adaptsqlite.NewProfileRepo(ds.db).Get(context.Background(), "rescue")
		assert.ErrorIs(t, err, provider.ErrProfileNotFound, "startup gave SeedBatch no bundled rescue candidate")

		// The catalog fully recovers and the config seed stores.
		catalog.setUp(false, false)
		bundledRootTick(t, catalog.ticks)
		rootReports(t, ds, 3)
		require.Eventually(t, func() bool {
			if _, err := adaptsqlite.NewProfileRepo(ds.db).Get(context.Background(), "rescue"); err != nil {
				return false
			}
			_, ok := pendingProfile(t, ds, "rescue")
			return !ok
		}, 10*time.Second, 50*time.Millisecond, "the config seed stores once the catalog recovers")
		rescue := storedProfile(t, ds, "rescue")
		assert.Equal(t, &provider.FollowTarget{Provider: "anthropic", Tier: "sonnet"}, rescue.FollowTarget)
		assert.Equal(t, []string{"Read", "Grep"}, rescue.AllowedTools)
		assert.Equal(t, "claude-sonnet-5-5", rescue.Model)
	})

	t.Run("a permanently invalid pinned seed is still repaired", func(t *testing.T) {
		configPath := prepareRootDB(t, "samples:\n  seed: false\n"+configRescuePinnedProfiles, false, func(t *testing.T, db *sql.DB) {
			writeMarker(t, db)
			recordDefaultSeeds(t, db, "config", "rescue")
			insertPendingSeed(t, db, provider.Profile{
				Alias: "rescue", Kind: provider.ProfileKindAgent, Backend: "claude-code",
				SelectionMode: provider.SelectionPinned, Model: "sonnet",
			}, 0)
		})
		ds := bootRootAt(t, configPath, &shippedCatalog{})
		require.Eventually(t, func() bool {
			_, err := adaptsqlite.NewProfileRepo(ds.db).Get(context.Background(), "rescue")
			return err == nil
		}, 10*time.Second, 50*time.Millisecond, "the invalid pinned original is repaired from the config candidate")
		rescue := storedProfile(t, ds, "rescue")
		assert.Equal(t, provider.SelectionPinned, rescue.SelectionMode)
		assert.Equal(t, "claude-sonnet-4-5-20250929", rescue.Model)
		_, pending := pendingProfile(t, ds, "rescue")
		assert.False(t, pending)
	})

	t.Run("a fresh boot whose candidates are all recorded leaves the snapshot open", func(t *testing.T) {
		configPath := prepareRootDB(t, "samples:\n  seed: false\nprofiles: []\n", false, nil)
		catalog := &shippedCatalog{down: true, ticks: make(chan time.Time), intervals: make(chan time.Duration, 4)}
		ds := bootRootAt(t, configPath, catalog)
		rootTicker(t, catalog.intervals)
		var profiles int
		require.NoError(t, ds.db.QueryRow(`SELECT COUNT(*) FROM profiles`).Scan(&profiles))
		assert.Zero(t, profiles, "nothing is stored while the catalog is down")
		assert.Zero(t, markerCount(t, ds), "the snapshot stays open when every candidate is recorded")

		// A config-only alias added before a later boot is still snapshotted then.
		ds.Close(context.Background())
		require.NoError(t, os.WriteFile(configPath, []byte("samples:\n  seed: false\nprofiles:\n  - alias: \"extra\"\n    kind: \"chat\"\n    model: \"claude-sonnet-4-5-20250929\"\n"), 0600))
		catalog.setUp(false, false)
		ds = bootRootAt(t, configPath, catalog)
		rootTicker(t, catalog.intervals)
		require.Eventually(t, func() bool {
			_, err := adaptsqlite.NewProfileRepo(ds.db).Get(context.Background(), "extra")
			return err == nil
		}, 10*time.Second, 50*time.Millisecond, "the config-only alias is snapshotted and seeded")
		extra := storedProfile(t, ds, "extra")
		assert.Equal(t, provider.SelectionPinned, extra.SelectionMode)
		assert.Equal(t, "claude-sonnet-4-5-20250929", extra.Model)
		assert.Equal(t, provider.ProfileKindChat, extra.Kind)
	})

	t.Run("a corrected config entry repairs a following seed that can never be stored, during an outage", func(t *testing.T) {
		capsPath := lunaRouteCapsFile(t, "lunaroute_models:\n  glm-5.3: {}\n")
		configYAML := "samples:\n  seed: false\ncapabilitiespath: " + capsPath + "\nprofiles:\n  - alias: \"rescue\"\n    kind: \"chat\"\n    connectionref: \"lr\"\n    model: \"glm-5.3\"\n"
		configPath := prepareRootDB(t, configYAML, false, func(t *testing.T, db *sql.DB) {
			writeMarker(t, db)
			recordDefaultSeeds(t, db, "config", "rescue")
			insertPendingSeed(t, db, provider.Profile{
				Alias: "rescue", Kind: provider.ProfileKindChat, ConnectionRef: "lr",
				SelectionMode: provider.SelectionFollowing,
				FollowTarget:  &provider.FollowTarget{Provider: "anthropic", Tier: "sonnet"},
			}, 0)
		})
		ephemeralMasterKey(t)
		// The connection row only: no credential, nothing credential-shaped.
		db, err := adaptsqlite.Open(os.Getenv("ARBITRON_DATABASE_PATH"))
		require.NoError(t, err)
		_, err = db.Exec(`INSERT INTO connections (name, provider, base_url, extras, api_key_cipher, api_key_nonce) VALUES ('lr', 'lunaroute', '', '{}', x'', x'')`)
		require.NoError(t, err)
		require.NoError(t, db.Close())

		catalog := &shippedCatalog{down: true, ticks: make(chan time.Time), intervals: make(chan time.Duration, 4)}
		ds := bootRootAt(t, configPath, catalog)
		rootTicker(t, catalog.intervals)
		bundledRootTick(t, catalog.ticks)
		rootReports(t, ds, 1)
		require.Eventually(t, func() bool {
			if _, err := adaptsqlite.NewProfileRepo(ds.db).Get(context.Background(), "rescue"); err != nil {
				return false
			}
			_, ok := pendingProfile(t, ds, "rescue")
			return !ok
		}, 10*time.Second, 50*time.Millisecond, "the config candidate repairs the never-storable original while the catalog is down")
		rescue := storedProfile(t, ds, "rescue")
		assert.Equal(t, provider.SelectionPinned, rescue.SelectionMode)
		assert.Equal(t, "glm-5.3", rescue.Model)
		assert.Equal(t, "lr", rescue.ConnectionRef)
		assert.Equal(t, provider.ProfileKindChat, rescue.Kind)
	})

	t.Run("a later config edit replaces a pending config seed once it prepares", func(t *testing.T) {
		configPath := prepareRootDB(t, "samples:\n  seed: false\n"+configRescueProfiles, false, nil)
		catalog := &shippedCatalog{down: true, ticks: make(chan time.Time), intervals: make(chan time.Duration, 4)}
		ds := bootRootAt(t, configPath, catalog)
		rootTicker(t, catalog.intervals)
		p, ok := pendingProfile(t, ds, "rescue")
		require.True(t, ok)
		assert.Equal(t, &provider.FollowTarget{Provider: "anthropic", Tier: "sonnet"}, p.FollowTarget)

		// The config entry is edited to follow opus while the seed is pending.
		ds.Close(context.Background())
		edited := `samples:
  seed: false
profiles:
  - alias: "rescue"
    kind: "agent"
    backend: "claude-code"
    selection_mode: "following"
    follow_target: { provider: "anthropic", tier: "opus" }
    allowedtools: ["Read", "Grep"]
`
		require.NoError(t, os.WriteFile(configPath, []byte(edited), 0600))
		catalog.setUp(false, true)
		ds = bootRootAt(t, configPath, catalog)
		rootTicker(t, catalog.intervals)
		bundledRootTick(t, catalog.ticks)
		rootReports(t, ds, 1)
		require.Eventually(t, func() bool {
			if _, err := adaptsqlite.NewProfileRepo(ds.db).Get(context.Background(), "rescue"); err != nil {
				return false
			}
			_, ok := pendingProfile(t, ds, "rescue")
			return !ok
		}, 10*time.Second, 50*time.Millisecond, "the newest config entry wins while the alias is pending")
		rescue := storedProfile(t, ds, "rescue")
		assert.Equal(t, &provider.FollowTarget{Provider: "anthropic", Tier: "opus"}, rescue.FollowTarget,
			"the edited config entry replaced the pending original")
		assert.Equal(t, []string{"Read", "Grep"}, rescue.AllowedTools)
		assert.Equal(t, "claude-opus-5-5", rescue.Model)
	})

	t.Run("outage, then admin create and delete", func(t *testing.T) {
		configPath := prepareRootDB(t, "", false, nil)
		catalog := &shippedCatalog{down: true, ticks: make(chan time.Time), intervals: make(chan time.Duration, 4)}
		ds := bootRootAt(t, configPath, catalog)
		rootTicker(t, catalog.intervals)
		originals := pendingSeedOriginals(t, ds)
		require.Contains(t, originals, "rescue")
		require.Contains(t, originals, "coder")
		_, err := adaptsqlite.NewProfileRepo(ds.db).Get(context.Background(), "rescue")
		require.ErrorIs(t, err, provider.ErrProfileNotFound)

		ctx := adminCtxForLocalUser(t, ds)
		// A pinned create needs no catalog evidence, so the admin surface can
		// create the profile during the outage.
		_, _, err = ds.profileSvc.Create(ctx, provider.Profile{
			Alias: "rescue", Kind: provider.ProfileKindAgent, Backend: "claude-code",
			Model: "claude-sonnet-4-5-20250929", SelectionMode: provider.SelectionPinned,
		})
		require.NoError(t, err)
		require.NoError(t, ds.profileSvc.Delete(ctx, "rescue"))
		_, pending := pendingProfile(t, ds, "rescue")
		assert.False(t, pending, "deleting the profile drops its pending seed")

		catalog.setUp(false, false)
		bundledRootTick(t, catalog.ticks)
		rootReports(t, ds, 1)
		require.Eventually(t, func() bool {
			if _, err := adaptsqlite.NewProfileRepo(ds.db).Get(context.Background(), "coder"); err != nil {
				return false
			}
			_, ok := pendingProfile(t, ds, "coder")
			return !ok
		}, 10*time.Second, 50*time.Millisecond, "the recovered catalog seeds the still-pending coder")
		notStoredAndNotPending(t, ds, "rescue")

		ds.Close(context.Background())
		ds = bootRootAt(t, configPath, catalog)
		notStoredAndNotPending(t, ds, "rescue")
	})

	t.Run("outage, then a config override", func(t *testing.T) {
		configPath := prepareRootDB(t, "", false, nil)
		catalog := &shippedCatalog{down: true, ticks: make(chan time.Time), intervals: make(chan time.Duration, 4)}
		ds := bootRootAt(t, configPath, catalog)
		rootTicker(t, catalog.intervals)
		p, ok := pendingProfile(t, ds, "rescue")
		require.True(t, ok)
		require.Equal(t, &provider.FollowTarget{Provider: "anthropic", Tier: "opus"}, p.FollowTarget,
			"the bundled rescue is pending while the catalog is down")
		require.Equal(t, provider.EffortMedium, p.Effort)

		ds.Close(context.Background())
		appendConfigBlock(t, configPath, "\n"+configRescueProfiles)
		ds = bootRootAt(t, configPath, catalog)
		rootTicker(t, catalog.intervals)
		bundledRootTick(t, catalog.ticks)
		rootReports(t, ds, 1)
		p, ok = pendingProfile(t, ds, "rescue")
		require.True(t, ok, "the bundled rescue stays pending through the outage")
		require.Equal(t, &provider.FollowTarget{Provider: "anthropic", Tier: "sonnet"}, p.FollowTarget,
			"the pending bundled candidate is replaced by the config's straight away")
		require.Equal(t, "config", defaultSeedSource(t, ds.db, "rescue"))

		catalog.setUp(false, false)
		bundledRootTick(t, catalog.ticks)
		rootReports(t, ds, 2)
		require.Eventually(t, func() bool {
			if _, err := adaptsqlite.NewProfileRepo(ds.db).Get(context.Background(), "rescue"); err != nil {
				return false
			}
			_, ok := pendingProfile(t, ds, "rescue")
			return !ok
		}, 10*time.Second, 50*time.Millisecond, "the config's rescue seeds once the catalog recovers")
		rescue := storedProfile(t, ds, "rescue")
		assert.Equal(t, &provider.FollowTarget{Provider: "anthropic", Tier: "sonnet"}, rescue.FollowTarget)
		assert.Equal(t, []string{"Read", "Grep"}, rescue.AllowedTools)
		assert.Equal(t, "claude-sonnet-5-5", rescue.Model)
		_, pending := pendingProfile(t, ds, "rescue")
		assert.False(t, pending, "nothing is pending for rescue")
	})
}

// TestBundledDefaultProfiles_EnqueueFailureAbortsBoot: a failing bundled-offer
// write is a failing dependency of the boot itself. The offer is one
// transaction, so a fault on the last alias leaves no record row and no
// pending row, startWork fails, and the same database seeds cleanly once the
// fault is gone.
func TestBundledDefaultProfiles_EnqueueFailureAbortsBoot(t *testing.T) {
	configPath := prepareRootDB(t, "", false, func(t *testing.T, db *sql.DB) {
		_, err := db.Exec(`CREATE TRIGGER fault_seed BEFORE INSERT ON profile_default_seed WHEN NEW.alias = 'toil' BEGIN SELECT RAISE(ABORT, 'injected fault'); END`)
		require.NoError(t, err)
	})

	t.Setenv("ARBITRON_SAMPLES_SEED", "false")
	useFakeClaude(t)
	ctx := context.Background()
	ds, err := initDomainWithModelDependencies(ctx, configPath, (&shippedCatalog{}).deps())
	require.NoError(t, err)
	t.Cleanup(func() { ds.Close(ctx) })
	err = ds.Start(ctx)
	require.Error(t, err, "a faulted bundled offer aborts the boot")
	assert.Contains(t, err.Error(), "seeding profiles")

	var recorded, pending int
	require.NoError(t, ds.db.QueryRow(`SELECT COUNT(*) FROM profile_default_seed`).Scan(&recorded))
	require.NoError(t, ds.db.QueryRow(`SELECT COUNT(*) FROM profile_seed_pending`).Scan(&pending))
	assert.Zero(t, recorded, "the faulted offer rolled back every record row")
	assert.Zero(t, pending, "the faulted offer journaled nothing")

	// The fault is a database object, not a boot condition: once it is gone
	// the same install boots and seeds every bundled default.
	ds.Close(ctx)
	db, err := adaptsqlite.Open(os.Getenv("ARBITRON_DATABASE_PATH"))
	require.NoError(t, err)
	_, err = db.Exec(`DROP TRIGGER fault_seed`)
	require.NoError(t, err)
	require.NoError(t, db.Close())
	ds = bootRootAt(t, configPath, &shippedCatalog{})
	for _, alias := range bundledAliases() {
		stored := storedProfile(t, ds, alias)
		assert.Equal(t, bundledWantModel[alias], stored.Model, alias)
	}
}
