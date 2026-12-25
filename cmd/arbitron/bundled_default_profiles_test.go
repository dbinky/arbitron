package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	adapterconfig "github.com/arbitron/arbitron/adapter/config"
	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	domainconfig "github.com/arbitron/arbitron/domain/config"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// bundledRootModel is the newest eligible model of each bundled alias's tier
// on shippedDefaultsCatalog, fixed here independently of BundledDefaults.
var bundledRootModel = map[string]string{
	"default-chat":  "claude-sonnet-5-5",
	"default-agent": "claude-sonnet-5-5",
	"assessor":      "claude-sonnet-5-5",
	"interviewer":   "claude-opus-5-5",
	"planner":       "claude-opus-5-5",
	"reviewer":      "claude-sonnet-5-5",
	"coder":         "claude-sonnet-5-5",
	"rescue":        "claude-opus-5-5",
	"toil":          "claude-haiku-4-5",
	"judge":         "gpt-6.2-sol",
	"second-judge":  "gpt-6.2-sol",
}

// bundledRootEffort is the effort SQLite must hold after a bundled seed. An
// empty bundled effort is stored as EffortDefault.
var bundledRootEffort = map[string]provider.Effort{
	"default-chat":  provider.EffortDefault,
	"default-agent": provider.EffortDefault,
	"assessor":      provider.EffortDefault,
	"interviewer":   provider.EffortHigh,
	"planner":       provider.EffortHigh,
	"reviewer":      provider.EffortDefault,
	"coder":         provider.EffortDefault,
	"rescue":        provider.EffortMedium,
	"toil":          provider.EffortDefault,
	"judge":         provider.EffortHigh,
	"second-judge":  provider.EffortMedium,
}

const rescueConfigEntry = `  - alias: "rescue"
    kind: "agent"
    backend: "claude-code"
    selection_mode: "following"
    follow_target: { provider: "anthropic", tier: "sonnet" }
    allowedtools: ["Read", "Grep"]
`

const rescueConfigYAML = "profiles:\n" + rescueConfigEntry

const pinnedRescueConfigYAML = `profiles:
  - alias: "rescue"
    kind: "agent"
    backend: "claude-code"
    selection_mode: "pinned"
    model: "claude-sonnet-4-5-20250929"
    allowedtools: ["Read", "Grep"]
`

func keyFreeConfigRoot(t *testing.T) (configPath string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ARBITRON_MASTER_KEY", "")
	t.Setenv("ANTHROPIC_API_KEY", "")
	root := t.TempDir()
	ws := filepath.Join(root, "workspaces")
	require.NoError(t, os.MkdirAll(ws, 0700))
	t.Setenv("ARBITRON_DATABASE_PATH", filepath.Join(root, "arbitron.db"))
	t.Setenv("ARBITRON_WORKSPACE_PATH", ws)
	t.Setenv("ARBITRON_LOGGING_FILE", filepath.Join(root, "arbitron.log"))
	return filepath.Join(root, "config.yaml")
}

func ephemeralMasterKey(t *testing.T) {
	t.Helper()
	key := make([]byte, 32)
	_, err := rand.Read(key)
	require.NoError(t, err)
	t.Setenv("ARBITRON_MASTER_KEY", base64.StdEncoding.EncodeToString(key))
}

func prepareRootDB(t *testing.T, configYAML string, legacy bool, seed func(*testing.T, *sql.DB)) (configPath string) {
	t.Helper()
	configPath = keyFreeConfigRoot(t)
	if configYAML == "" {
		_, err := adapterconfig.Load(configPath)
		require.NoError(t, err, "a fresh install writes the shipped default config")
	} else {
		require.NoError(t, os.WriteFile(configPath, []byte(configYAML), 0o600))
	}
	dbPath := filepath.Join(filepath.Dir(configPath), "arbitron.db")
	db, err := adaptsqlite.Open(dbPath)
	require.NoError(t, err)
	if legacy {
		migrateRootDBTo041(t, db)
	} else {
		require.NoError(t, adaptsqlite.RunMigrations(db))
	}
	if seed != nil {
		seed(t, db)
	}
	require.NoError(t, db.Close())
	return configPath
}

// migrateRootDBTo041 builds the legacy fixture from the up files: the ledger as
// RunMigrations creates it, then every migration through 041. Rolling later
// migrations back instead would leave their added columns behind.
func migrateRootDBTo041(t *testing.T, db *sql.DB) {
	t.Helper()
	ups, err := filepath.Glob(filepath.Join("..", "..", "adapter", "sqlite", "migrations", "*.up.sql"))
	require.NoError(t, err)
	require.NotEmpty(t, ups)
	sort.Strings(ups)
	var highest int
	_, err = fmt.Sscanf(filepath.Base(ups[len(ups)-1]), "%d_", &highest)
	require.NoError(t, err)
	require.Equal(t, 43, highest,
		"this fixture stops at migration 041; a later migration needs the fixture reviewed")

	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY,
		applied_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ'))
	)`)
	require.NoError(t, err)
	for _, path := range ups {
		var version int
		_, err := fmt.Sscanf(filepath.Base(path), "%d_", &version)
		require.NoError(t, err)
		if version > 41 {
			break
		}
		body, err := os.ReadFile(path)
		require.NoError(t, err)
		tx, err := db.Begin()
		require.NoError(t, err)
		_, err = tx.Exec(string(body))
		require.NoError(t, err, path)
		_, err = tx.Exec(`INSERT INTO schema_migrations (version) VALUES (?)`, version)
		require.NoError(t, err)
		require.NoError(t, tx.Commit())
	}
}

func openRootDB(t *testing.T, configPath string) *sql.DB {
	t.Helper()
	db, err := adaptsqlite.Open(filepath.Join(filepath.Dir(configPath), "arbitron.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func bootRootAt(t *testing.T, configPath string, catalog *shippedCatalog) *domainStack {
	t.Helper()
	if catalog == nil {
		catalog = &shippedCatalog{}
	}
	t.Setenv("ARBITRON_SAMPLES_SEED", "false")
	useFakeClaude(t)
	useFakeCodex(t, "gpt-6.1-sol", "gpt-6.2-sol")
	ctx := context.Background()
	ds, err := initDomainWithModelDependencies(ctx, configPath, catalog.deps())
	require.NoError(t, err)
	t.Cleanup(func() { ds.Close(ctx) })
	require.NoError(t, ds.Start(ctx))
	// Start returns once the loop is running, not once its immediate cycle has
	// finished: the loop builds its ticker first and then refreshes. Wait for
	// that cycle (the refresh and the pending-seed retry behind it) so the
	// subtests below observe a settled root and their first tick reaches a loop
	// that is already waiting for one, whatever the machine's load.
	if settled := ds.modelRefresh.initialPass(); settled != nil {
		select {
		case <-settled:
		case <-time.After(30 * time.Second):
			t.Fatal("the immediate scheduled cycle did not finish")
		}
	}
	return ds
}

func setCatalogDown(catalog *shippedCatalog, down bool) {
	catalog.mu.Lock()
	defer catalog.mu.Unlock()
	catalog.down = down
}

func setCatalogWithoutSonnet(catalog *shippedCatalog, without bool) {
	catalog.mu.Lock()
	defer catalog.mu.Unlock()
	catalog.withoutSonnet = without
}

func recordAllBundledDefaults(t *testing.T, db *sql.DB) {
	t.Helper()
	for _, p := range provider.BundledDefaults() {
		_, err := db.Exec(`INSERT INTO profile_default_seed (alias, offered_at, source) VALUES (?, '2026-01-01T00:00:00Z', '')`, p.Alias)
		require.NoError(t, err)
	}
}

func insertMarker(t *testing.T, db *sql.DB) {
	t.Helper()
	_, err := db.Exec(`INSERT OR IGNORE INTO profile_seed_state (id) VALUES (1)`)
	require.NoError(t, err)
}

func insertPending(t *testing.T, db *sql.DB, p provider.Profile, position int) {
	t.Helper()
	body, err := json.Marshal(p)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO profile_seed_pending (alias, position, profile_json) VALUES (?, ?, ?)`, p.Alias, position, string(body))
	require.NoError(t, err)
}

func recordDefault(t *testing.T, db *sql.DB, alias, source string) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO profile_default_seed (alias, offered_at, source) VALUES (?, '2026-01-01T00:00:00Z', ?)`, alias, source)
	require.NoError(t, err)
}

func rootPendingProfile(t *testing.T, ds *domainStack, alias string) (provider.Profile, bool) {
	t.Helper()
	raw, ok := pendingSeedOriginals(t, ds)[alias]
	if !ok {
		return provider.Profile{}, false
	}
	var p provider.Profile
	require.NoError(t, json.Unmarshal([]byte(raw), &p))
	return p, true
}

func rootSeedSource(t *testing.T, ds *domainStack, alias string) (string, bool) {
	t.Helper()
	var source string
	err := ds.db.QueryRow(`SELECT source FROM profile_default_seed WHERE alias = ?`, alias).Scan(&source)
	if err == sql.ErrNoRows {
		return "", false
	}
	require.NoError(t, err)
	return source, true
}

func rootSeedRecorded(t *testing.T, ds *domainStack, alias string) bool {
	t.Helper()
	var n int
	require.NoError(t, ds.db.QueryRow(`SELECT COUNT(*) FROM profile_default_seed WHERE alias = ?`, alias).Scan(&n))
	return n > 0
}

func rootReportCount(t *testing.T, ds *domainStack) int {
	t.Helper()
	view, err := ds.catalogStore.Snapshot(context.Background())
	require.NoError(t, err)
	return len(view.Reports)
}

// rootTickAndReports drives one scheduled cycle and waits for the report it
// commits. The tick lands only once the loop is waiting for one again, so the
// report waited for belongs to this tick and cannot be the previous cycle's.
// Under -race a cycle that retries the pending seeds can outlast the shared
// rootTick helper's two-second send guard, so the tick is retried until the
// loop is ready: a slow cycle must not read as a loop that stopped consuming
// ticks, which is what rootTicker and rootReports still check.
func rootTickAndReports(t *testing.T, ds *domainStack, ticks chan time.Time) {
	t.Helper()
	before := rootReportCount(t, ds)
	require.Eventually(t, func() bool {
		select {
		case ticks <- time.Now():
			return true
		default:
			return false
		}
	}, 30*time.Second, 5*time.Millisecond, "root ticker not consumed")
	rootReports(t, ds, before+1)
}

func rootProfile(t *testing.T, ds *domainStack, alias string) (provider.Profile, error) {
	t.Helper()
	return ds.profileSvc.Get(adminCtxForLocalUser(t, ds), alias)
}

func waitProfileStored(t *testing.T, ds *domainStack, alias string) provider.Profile {
	t.Helper()
	var stored provider.Profile
	require.Eventually(t, func() bool {
		p, err := rootProfile(t, ds, alias)
		if err != nil {
			return false
		}
		stored = p
		return true
	}, 10*time.Second, 20*time.Millisecond, "%s is stored", alias)
	return stored
}

func waitSeedSettled(t *testing.T, ds *domainStack, alias string) {
	t.Helper()
	require.Eventually(t, func() bool {
		_, pending := rootPendingProfile(t, ds, alias)
		_, err := rootProfile(t, ds, alias)
		return !pending && err == nil
	}, 10*time.Second, 20*time.Millisecond, "%s is stored and no longer pending", alias)
}

func assertFreshBundledProfile(t *testing.T, ds *domainStack, alias string) {
	t.Helper()
	stored, err := rootProfile(t, ds, alias)
	require.NoError(t, err, "%s must be stored by a healthy first boot", alias)
	assert.Equal(t, provider.SelectionFollowing, stored.SelectionMode, alias)
	assert.Equal(t, bundledRootModel[alias], stored.Model, "%s follows the newest usable base model of its tier", alias)
	assert.Equal(t, bundledRootEffort[alias], stored.Effort, "%s stores its bundled effort", alias)
	assert.Equal(t, provider.ContextDefault, stored.ContextWindow, "%s leaves the context axis at its default", alias)
}

func TestPauseHoldStore_LegacyBoot(t *testing.T) {
	configPath := prepareRootDB(t, "", true, nil)
	before := openRootDB(t, configPath)
	var highest, ledger, columns int
	require.NoError(t, before.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&highest))
	require.Equal(t, 41, highest)
	require.NoError(t, before.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version IN (42, 43)`).Scan(&ledger))
	require.Zero(t, ledger)
	require.NoError(t, before.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('instances') WHERE name = 'pause_hold'`).Scan(&columns))
	require.Zero(t, columns)
	require.NoError(t, before.Close())

	ds := bootRootAt(t, configPath, &shippedCatalog{})
	for _, version := range []int{42, 43} {
		var applied int
		require.NoError(t, ds.db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version = ?`, version).Scan(&applied))
		assert.Equal(t, 1, applied, "migration %d is applied once", version)
	}
}

func TestBundledDefaultProfiles_Root(t *testing.T) {
	t.Run("fresh", func(t *testing.T) {
		configPath := keyFreeConfigRoot(t)
		_, err := adapterconfig.Load(configPath)
		require.NoError(t, err)
		require.FileExists(t, configPath, "a fresh install writes the shipped default config")
		t.Setenv("ARBITRON_SAMPLES_SEED", "false")
		useFakeClaude(t)
		useFakeCodex(t, "gpt-6.1-sol", "gpt-6.2-sol")

		ctx := context.Background()
		ds, err := initDomainWithModelDependencies(ctx, configPath, (&shippedCatalog{}).deps())
		require.NoError(t, err)
		t.Cleanup(func() { ds.Close(ctx) })
		require.NoError(t, ds.Start(ctx))

		for _, bundled := range provider.BundledDefaults() {
			assertFreshBundledProfile(t, ds, bundled.Alias)
			assert.True(t, rootSeedRecorded(t, ds, bundled.Alias), "%s is recorded as offered", bundled.Alias)
			source, ok := rootSeedSource(t, ds, bundled.Alias)
			require.True(t, ok)
			assert.Equal(t, "bundled", source)
		}
		assert.Empty(t, pendingSeedOriginals(t, ds), "no bundled default is left pending after a healthy first boot")
		require.Len(t, bundledRootModel, len(provider.BundledDefaults()))
	})

	t.Run("marker-free, already recorded", func(t *testing.T) {
		configPath := prepareRootDB(t, `profiles:
  - alias: "rescue"
    kind: "agent"
    backend: "claude-code"
    selection_mode: "following"
    follow_target: { provider: "anthropic", tier: "sonnet" }
    allowedtools: ["Read", "Grep"]
  - alias: "extra"
    kind: "chat"
    selection_mode: "following"
    follow_target: { provider: "anthropic", tier: "sonnet" }
`, false, func(t *testing.T, db *sql.DB) {
			recordAllBundledDefaults(t, db)
		})
		ds := bootRootAt(t, configPath, &shippedCatalog{})
		for _, bundled := range provider.BundledDefaults() {
			_, err := rootProfile(t, ds, bundled.Alias)
			assert.ErrorIs(t, err, provider.ErrProfileNotFound, "%s was already recorded and is not offered again", bundled.Alias)
			_, pending := rootPendingProfile(t, ds, bundled.Alias)
			assert.False(t, pending, "%s is not pending", bundled.Alias)
		}
		var marker int
		require.NoError(t, ds.db.QueryRow(`SELECT COUNT(*) FROM profile_seed_state`).Scan(&marker))
		assert.Equal(t, 1, marker, "the snapshot still marks the database initialized")
		extra, err := rootProfile(t, ds, "extra")
		require.NoError(t, err)
		assert.Equal(t, provider.SelectionFollowing, extra.SelectionMode)
		assert.Equal(t, "claude-sonnet-5-5", extra.Model)
		assert.Equal(t, provider.EffortDefault, extra.Effort)
		assert.Equal(t, provider.ContextDefault, extra.ContextWindow)
	})

	t.Run("upgrade", func(t *testing.T) {
		legacy := []string{"default-chat", "default-agent", "interviewer", "planner", "reviewer", "coder"}
		configPath := prepareRootDB(t, "", true, func(t *testing.T, db *sql.DB) {
			insertMarker(t, db)
			repo := adaptsqlite.NewProfileRepo(db)
			for _, alias := range legacy {
				kind := provider.ProfileKindAgent
				if alias == "default-chat" || alias == "default-agent" {
					kind = provider.ProfileKindChat
				}
				require.NoError(t, repo.Create(context.Background(), provider.Profile{
					Alias: alias, Kind: kind, SelectionMode: provider.SelectionPinned, Model: "claude-sonnet-5-5",
				}))
			}
		})
		check := openRootDB(t, configPath)
		var hasTable int
		require.NoError(t, check.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='profile_default_seed'`).Scan(&hasTable))
		assert.Zero(t, hasTable, "the fixture returns the database to before the record")
		var pending int
		require.NoError(t, check.QueryRow(`SELECT COUNT(*) FROM profile_seed_pending`).Scan(&pending))
		assert.Zero(t, pending)

		ds := bootRootAt(t, configPath, &shippedCatalog{})
		ctx := adminCtxForLocalUser(t, ds)
		for _, alias := range legacy {
			p, err := rootProfile(t, ds, alias)
			require.NoError(t, err)
			assert.Equal(t, "claude-sonnet-5-5", p.Model, "%s keeps its model", alias)
			assert.Equal(t, int64(1), p.Revision, "%s keeps its revision", alias)
		}
		for _, alias := range []string{"rescue", "toil", "assessor"} {
			p := waitProfileStored(t, ds, alias)
			assert.Equal(t, bundledRootModel[alias], p.Model, "%s is offered at the upgrade boot", alias)
		}
		require.NoError(t, ds.profileSvc.Delete(ctx, "assessor"))
		ds.Close(context.Background())
		again := bootRootAt(t, configPath, &shippedCatalog{})
		_, err := rootProfile(t, again, "assessor")
		assert.ErrorIs(t, err, provider.ErrProfileNotFound, "a legacy default deleted again stays deleted")
	})

	t.Run("upgrade with a config rescue", func(t *testing.T) {
		legacy := map[string]provider.ProfileKind{
			"default-chat": provider.ProfileKindChat, "default-agent": provider.ProfileKindAgent,
			"interviewer": provider.ProfileKindAgent, "planner": provider.ProfileKindAgent,
			"reviewer": provider.ProfileKindAgent, "coder": provider.ProfileKindAgent,
		}
		configPath := prepareRootDB(t, rescueConfigYAML, true, func(t *testing.T, db *sql.DB) {
			insertMarker(t, db)
			repo := adaptsqlite.NewProfileRepo(db)
			for alias, kind := range legacy {
				require.NoError(t, repo.Create(context.Background(), provider.Profile{
					Alias: alias, Kind: kind, SelectionMode: provider.SelectionPinned, Model: "claude-sonnet-5-5",
				}))
			}
		})
		ds := bootRootAt(t, configPath, &shippedCatalog{})
		rescue := waitProfileStored(t, ds, "rescue")
		assert.Equal(t, provider.SelectionFollowing, rescue.SelectionMode)
		assert.Equal(t, "claude-sonnet-5-5", rescue.Model)
		assert.Equal(t, []string{"Read", "Grep"}, rescue.AllowedTools)
		assert.Equal(t, provider.EffortDefault, rescue.Effort)
	})

	t.Run("fresh with a config rescue", func(t *testing.T) {
		configPath := prepareRootDB(t, rescueConfigYAML, false, nil)
		ds := bootRootAt(t, configPath, &shippedCatalog{})
		rescue := waitProfileStored(t, ds, "rescue")
		assert.Equal(t, provider.SelectionFollowing, rescue.SelectionMode)
		assert.Equal(t, "claude-sonnet-5-5", rescue.Model)
		assert.Equal(t, []string{"Read", "Grep"}, rescue.AllowedTools)
	})

	t.Run("a deleted bundled default is not recreated", func(t *testing.T) {
		configPath := prepareRootDB(t, "", false, nil)
		ds := bootRootAt(t, configPath, &shippedCatalog{})
		waitProfileStored(t, ds, "coder")
		require.NoError(t, ds.profileSvc.Delete(adminCtxForLocalUser(t, ds), "coder"))
		ds.Close(context.Background())
		again := bootRootAt(t, configPath, &shippedCatalog{})
		_, err := rootProfile(t, again, "coder")
		assert.ErrorIs(t, err, provider.ErrProfileNotFound, "a deleted default stays deleted")
	})

	t.Run("admin profile kept", func(t *testing.T) {
		configPath := prepareRootDB(t, "", true, func(t *testing.T, db *sql.DB) {
			insertMarker(t, db)
			repo := adaptsqlite.NewProfileRepo(db)
			ctx := context.Background()
			p := provider.Profile{Alias: "rescue", Kind: provider.ProfileKindAgent, Backend: "claude-code",
				SelectionMode: provider.SelectionPinned, Model: "claude-sonnet-5-5", Effort: provider.EffortHigh}
			require.NoError(t, repo.Create(ctx, p))
			prior, err := repo.Get(ctx, "rescue")
			require.NoError(t, err)
			p.Model = "claude-opus-5-5"
			_, err = repo.UpdateExpected(ctx, prior, p)
			require.NoError(t, err)
		})
		ds := bootRootAt(t, configPath, &shippedCatalog{})
		rescue, err := rootProfile(t, ds, "rescue")
		require.NoError(t, err)
		assert.Equal(t, "claude-opus-5-5", rescue.Model)
		assert.Equal(t, provider.EffortHigh, rescue.Effort)
		assert.Equal(t, int64(2), rescue.Revision)
	})

	t.Run("repair keeps config precedence", func(t *testing.T) {
		configPath := prepareRootDB(t, pinnedRescueConfigYAML, true, func(t *testing.T, db *sql.DB) {
			insertMarker(t, db)
			insertPending(t, db, provider.Profile{Alias: "rescue", Kind: provider.ProfileKindAgent,
				Backend: "claude-code", SelectionMode: provider.SelectionPinned}, 0)
		})
		ds := bootRootAt(t, configPath, &shippedCatalog{})
		waitSeedSettled(t, ds, "rescue")
		rescue, err := rootProfile(t, ds, "rescue")
		require.NoError(t, err)
		assert.Equal(t, "claude-sonnet-4-5-20250929", rescue.Model)
		assert.Equal(t, []string{"Read", "Grep"}, rescue.AllowedTools)
		source, ok := rootSeedSource(t, ds, "rescue")
		require.True(t, ok)
		assert.Equal(t, "config", source)
	})

	t.Run("repair from the bundled list, profile write fails, then a config override", func(t *testing.T) {
		configPath := prepareRootDB(t, "", true, func(t *testing.T, db *sql.DB) {
			insertMarker(t, db)
			insertPending(t, db, provider.Profile{Alias: "rescue", Kind: provider.ProfileKindAgent,
				Backend: "claude-code", SelectionMode: provider.SelectionPinned}, 0)
			_, err := db.Exec(`CREATE TRIGGER fault_rescue BEFORE INSERT ON profiles WHEN NEW.alias = 'rescue' BEGIN SELECT RAISE(ABORT, 'injected fault'); END;`)
			require.NoError(t, err)
		})
		catalog := &shippedCatalog{ticks: make(chan time.Time)}
		ds := bootRootAt(t, configPath, catalog)
		rootTicker(t, catalog.intervals)
		rootTickAndReports(t, ds, catalog.ticks)
		require.Eventually(t, func() bool {
			p, pending := rootPendingProfile(t, ds, "rescue")
			source, recorded := rootSeedSource(t, ds, "rescue")
			return pending && recorded && source == "bundled" && p.FollowTarget != nil &&
				p.FollowTarget.Provider == "anthropic" && p.FollowTarget.Tier == "opus" && p.Effort == provider.EffortMedium
		}, 10*time.Second, 20*time.Millisecond, "the bundled candidate repairs the invalid original")
		_, err := rootProfile(t, ds, "rescue")
		assert.ErrorIs(t, err, provider.ErrProfileNotFound, "the injected fault refused the profile insert")
		ds.Close(context.Background())

		raw := openRootDB(t, configPath)
		_, err = raw.Exec(`DROP TRIGGER fault_rescue`)
		require.NoError(t, err)
		appendConfig(t, configPath, rescueConfigYAML)

		catalog = &shippedCatalog{ticks: make(chan time.Time)}
		again := bootRootAt(t, configPath, catalog)
		rootTicker(t, catalog.intervals)
		rootTickAndReports(t, again, catalog.ticks)
		waitSeedSettled(t, again, "rescue")
		rescue, err := rootProfile(t, again, "rescue")
		require.NoError(t, err)
		assert.Equal(t, provider.SelectionFollowing, rescue.SelectionMode)
		assert.Equal(t, "claude-sonnet-5-5", rescue.Model)
		assert.Equal(t, []string{"Read", "Grep"}, rescue.AllowedTools)
	})

	t.Run("upgrade with a frozen stock coder and a new override", func(t *testing.T) {
		oldCoder := adapterconfig.ProfilesFromConfig([]domainconfig.ProfileConfig{{
			Alias: "coder", Kind: "agent", Backend: "claude-code", SelectionMode: "following",
			FollowTarget: &domainconfig.FollowTargetConfig{Provider: "anthropic", Tier: "opus"},
			AllowedTools: []string{"Read", "Write", "Edit", "Grep", "Glob", "Bash"},
		}})[0]
		t.Run("config coder wins", func(t *testing.T) {
			configPath := prepareRootDB(t, `profiles:
  - alias: "coder"
    kind: "agent"
    backend: "claude-code"
    selection_mode: "following"
    follow_target: { provider: "anthropic", tier: "sonnet" }
    allowedtools: ["Read", "Grep"]
`, true, func(t *testing.T, db *sql.DB) {
				insertMarker(t, db)
				insertPending(t, db, oldCoder, 0)
			})
			catalog := &shippedCatalog{ticks: make(chan time.Time)}
			ds := bootRootAt(t, configPath, catalog)
			rootTicker(t, catalog.intervals)
			rootTickAndReports(t, ds, catalog.ticks)
			waitSeedSettled(t, ds, "coder")
			coder, err := rootProfile(t, ds, "coder")
			require.NoError(t, err)
			assert.Equal(t, provider.SelectionFollowing, coder.SelectionMode)
			assert.Equal(t, "claude-sonnet-5-5", coder.Model)
			assert.Equal(t, []string{"Read", "Grep"}, coder.AllowedTools, "the config coder wins, not the stock Opus one")
		})
		t.Run("bundled coder wins without config", func(t *testing.T) {
			configPath := prepareRootDB(t, "", true, func(t *testing.T, db *sql.DB) {
				insertMarker(t, db)
				insertPending(t, db, oldCoder, 0)
			})
			catalog := &shippedCatalog{ticks: make(chan time.Time)}
			ds := bootRootAt(t, configPath, catalog)
			rootTicker(t, catalog.intervals)
			rootTickAndReports(t, ds, catalog.ticks)
			waitSeedSettled(t, ds, "coder")
			coder, err := rootProfile(t, ds, "coder")
			require.NoError(t, err)
			assert.Equal(t, provider.SelectionFollowing, coder.SelectionMode)
			assert.Equal(t, "claude-sonnet-5-5", coder.Model)
			assert.Equal(t, []string{"Read", "Write", "Edit", "Grep", "Glob", "Bash"}, coder.AllowedTools)
		})
	})

	t.Run("a config seed survives an outage", func(t *testing.T) {
		configPath := prepareRootDB(t, rescueConfigYAML, false, nil)
		catalog := &shippedCatalog{down: true, ticks: make(chan time.Time)}
		ds := bootRootAt(t, configPath, catalog)
		rootTicker(t, catalog.intervals)
		rescue, pending := rootPendingProfile(t, ds, "rescue")
		require.True(t, pending)
		assert.Equal(t, []string{"Read", "Grep"}, rescue.AllowedTools, "the pending original is the config's")
		source, ok := rootSeedSource(t, ds, "rescue")
		require.True(t, ok)
		assert.Equal(t, "config", source)
		ds.Close(context.Background())

		require.NoError(t, os.WriteFile(configPath, []byte("profiles: []\n"), 0o600))
		again := bootRootAt(t, configPath, catalog)
		rootTicker(t, catalog.intervals)
		rootTickAndReports(t, again, catalog.ticks)
		rescue, pending = rootPendingProfile(t, again, "rescue")
		require.True(t, pending)
		assert.Equal(t, []string{"Read", "Grep"}, rescue.AllowedTools, "the config seed is not replaced by the bundled default")
		_, err := rootProfile(t, again, "rescue")
		assert.ErrorIs(t, err, provider.ErrProfileNotFound)

		setCatalogDown(catalog, false)
		setCatalogWithoutSonnet(catalog, true)
		rootTickAndReports(t, again, catalog.ticks)
		waitSeedSettled(t, again, "planner")
		rescue, pending = rootPendingProfile(t, again, "rescue")
		require.True(t, pending, "the sonnet config seed stays pending while only opus can be prepared")
		assert.Equal(t, []string{"Read", "Grep"}, rescue.AllowedTools)
		source, ok = rootSeedSource(t, again, "rescue")
		require.True(t, ok)
		assert.Equal(t, "config", source)
		_, err = rootProfile(t, again, "rescue")
		assert.ErrorIs(t, err, provider.ErrProfileNotFound, "the bundled rescue candidate was left out")

		setCatalogWithoutSonnet(catalog, false)
		rootTickAndReports(t, again, catalog.ticks)
		waitSeedSettled(t, again, "rescue")
		rescue, err = rootProfile(t, again, "rescue")
		require.NoError(t, err)
		assert.Equal(t, "claude-sonnet-5-5", rescue.Model)
		assert.Equal(t, []string{"Read", "Grep"}, rescue.AllowedTools)
	})

	t.Run("a permanently invalid pinned seed is repaired", func(t *testing.T) {
		configPath := prepareRootDB(t, pinnedRescueConfigYAML, false, func(t *testing.T, db *sql.DB) {
			insertMarker(t, db)
			recordDefault(t, db, "rescue", "config")
			insertPending(t, db, provider.Profile{Alias: "rescue", Kind: provider.ProfileKindAgent,
				Backend: "claude-code", SelectionMode: provider.SelectionPinned, Model: "sonnet"}, 0)
		})
		ds := bootRootAt(t, configPath, &shippedCatalog{})
		waitSeedSettled(t, ds, "rescue")
		rescue, err := rootProfile(t, ds, "rescue")
		require.NoError(t, err)
		assert.Equal(t, provider.SelectionPinned, rescue.SelectionMode)
		assert.Equal(t, "claude-sonnet-4-5-20250929", rescue.Model)
	})

	t.Run("a fresh boot whose candidates are all recorded leaves the snapshot open", func(t *testing.T) {
		configPath := prepareRootDB(t, "profiles: []\n", false, nil)
		catalog := &shippedCatalog{down: true, ticks: make(chan time.Time)}
		ds := bootRootAt(t, configPath, catalog)
		rootTicker(t, catalog.intervals)
		var profiles, marker int
		require.NoError(t, ds.db.QueryRow(`SELECT COUNT(*) FROM profiles`).Scan(&profiles))
		require.NoError(t, ds.db.QueryRow(`SELECT COUNT(*) FROM profile_seed_state`).Scan(&marker))
		assert.Zero(t, profiles, "an outage at boot stores nothing")
		assert.Zero(t, marker, "the snapshot stays open while every candidate is a recorded bundled alias")
		ds.Close(context.Background())

		require.NoError(t, os.WriteFile(configPath, []byte(`profiles:
  - alias: "extra"
    kind: "chat"
    selection_mode: "pinned"
    model: "claude-sonnet-4-5-20250929"
`), 0o600))
		again := bootRootAt(t, configPath, &shippedCatalog{})
		require.Eventually(t, func() bool {
			p, err := rootProfile(t, again, "extra")
			return err == nil && p.Model == "claude-sonnet-4-5-20250929"
		}, 10*time.Second, 20*time.Millisecond, "the later config-only alias is snapshotted and stored")
	})

	t.Run("a corrected config entry repairs a following seed that can never be stored", func(t *testing.T) {
		capsPath := filepath.Join(t.TempDir(), "capabilities.yaml")
		require.NoError(t, os.WriteFile(capsPath, []byte("lunaroute_models:\n  glm-5.3: {}\n"), 0o600))
		configYAML := "capabilitiespath: " + capsPath + "\n" + `profiles:
  - alias: "rescue"
    kind: "chat"
    connectionref: "lr"
    selection_mode: "pinned"
    model: "glm-5.3"
`
		configPath := prepareRootDB(t, configYAML, false, func(t *testing.T, db *sql.DB) {
			insertMarker(t, db)
			recordDefault(t, db, "rescue", "config")
			insertPending(t, db, provider.Profile{Alias: "rescue", Kind: provider.ProfileKindChat,
				ConnectionRef: "lr", SelectionMode: provider.SelectionFollowing,
				FollowTarget: &provider.FollowTarget{Provider: "anthropic", Tier: "sonnet"}}, 0)
		})
		ephemeralMasterKey(t)
		raw := openRootDB(t, configPath)
		_, err := raw.Exec(`INSERT INTO connections (name, provider, base_url, extras, api_key_cipher, api_key_nonce)
			VALUES ('lr', 'lunaroute', 'https://gw.lunaroute.com', '{}', X'', X'')`)
		require.NoError(t, err)
		require.NoError(t, raw.Close())

		catalog := &shippedCatalog{down: true, ticks: make(chan time.Time)}
		ds := bootRootAt(t, configPath, catalog)
		rootTicker(t, catalog.intervals)
		rootTickAndReports(t, ds, catalog.ticks)
		waitSeedSettled(t, ds, "rescue")
		rescue, err := rootProfile(t, ds, "rescue")
		require.NoError(t, err)
		assert.Equal(t, provider.SelectionPinned, rescue.SelectionMode)
		assert.Equal(t, "glm-5.3", rescue.Model)
		assert.Equal(t, "lr", rescue.ConnectionRef)
	})

	t.Run("a later config edit replaces a pending config seed once it prepares", func(t *testing.T) {
		configPath := prepareRootDB(t, rescueConfigYAML, false, nil)
		catalog := &shippedCatalog{down: true, ticks: make(chan time.Time)}
		ds := bootRootAt(t, configPath, catalog)
		rootTicker(t, catalog.intervals)
		_, pending := rootPendingProfile(t, ds, "rescue")
		require.True(t, pending)
		ds.Close(context.Background())

		require.NoError(t, os.WriteFile(configPath, []byte(`profiles:
  - alias: "rescue"
    kind: "agent"
    backend: "claude-code"
    selection_mode: "following"
    follow_target: { provider: "anthropic", tier: "opus" }
    allowedtools: ["Read", "Grep"]
`), 0o600))
		setCatalogDown(catalog, false)
		setCatalogWithoutSonnet(catalog, true)
		again := bootRootAt(t, configPath, catalog)
		rootTicker(t, catalog.intervals)
		rootTickAndReports(t, again, catalog.ticks)
		waitSeedSettled(t, again, "rescue")
		rescue, err := rootProfile(t, again, "rescue")
		require.NoError(t, err)
		assert.Equal(t, provider.SelectionFollowing, rescue.SelectionMode)
		assert.Equal(t, &provider.FollowTarget{Provider: "anthropic", Tier: "opus"}, rescue.FollowTarget)
		assert.Equal(t, []string{"Read", "Grep"}, rescue.AllowedTools)
	})

	t.Run("outage, then admin create and delete", func(t *testing.T) {
		configPath := prepareRootDB(t, "", false, nil)
		catalog := &shippedCatalog{down: true, ticks: make(chan time.Time)}
		ds := bootRootAt(t, configPath, catalog)
		rootTicker(t, catalog.intervals)
		for _, alias := range []string{"rescue", "coder"} {
			_, pending := rootPendingProfile(t, ds, alias)
			assert.True(t, pending, "%s is pending during the outage", alias)
			_, err := rootProfile(t, ds, alias)
			assert.ErrorIs(t, err, provider.ErrProfileNotFound)
		}
		ctx := adminCtxForLocalUser(t, ds)
		_, _, err := ds.profileSvc.Create(ctx, provider.Profile{Alias: "rescue", Kind: provider.ProfileKindAgent,
			Backend: "claude-code", SelectionMode: provider.SelectionPinned, Model: "claude-sonnet-5-5"})
		if err != nil {
			// The admin surface may refuse a pinned create while the catalog is
			// down; the deletion path under test is the same after this raw store.
			storeProfileUnchecked(t, ctx, ds, provider.Profile{Alias: "rescue", Kind: provider.ProfileKindAgent,
				Backend: "claude-code", SelectionMode: provider.SelectionPinned, Model: "claude-sonnet-5-5"})
		}
		require.NoError(t, ds.profileSvc.Delete(ctx, "rescue"))
		_, pending := rootPendingProfile(t, ds, "rescue")
		assert.False(t, pending, "deleting a recorded default drops its pending seed")

		setCatalogDown(catalog, false)
		rootTickAndReports(t, ds, catalog.ticks)
		waitSeedSettled(t, ds, "coder")
		_, pending = rootPendingProfile(t, ds, "rescue")
		_, err = rootProfile(t, ds, "rescue")
		assert.False(t, pending)
		assert.ErrorIs(t, err, provider.ErrProfileNotFound)
		ds.Close(context.Background())

		again := bootRootAt(t, configPath, &shippedCatalog{})
		_, pending = rootPendingProfile(t, again, "rescue")
		_, err = rootProfile(t, again, "rescue")
		assert.False(t, pending)
		assert.ErrorIs(t, err, provider.ErrProfileNotFound, "a deleted default stays deleted across a restart")
	})

	t.Run("outage, then a config override", func(t *testing.T) {
		configPath := prepareRootDB(t, "", false, nil)
		catalog := &shippedCatalog{down: true, ticks: make(chan time.Time)}
		ds := bootRootAt(t, configPath, catalog)
		rootTicker(t, catalog.intervals)
		rescue, pending := rootPendingProfile(t, ds, "rescue")
		require.True(t, pending)
		assert.Equal(t, &provider.FollowTarget{Provider: "anthropic", Tier: "opus"}, rescue.FollowTarget)
		assert.Equal(t, provider.EffortMedium, rescue.Effort)
		ds.Close(context.Background())

		appendConfig(t, configPath, rescueConfigYAML)
		again := bootRootAt(t, configPath, catalog)
		rootTicker(t, catalog.intervals)
		rescue, pending = rootPendingProfile(t, again, "rescue")
		require.True(t, pending)
		assert.Equal(t, []string{"Read", "Grep"}, rescue.AllowedTools)
		source, ok := rootSeedSource(t, again, "rescue")
		require.True(t, ok)
		assert.Equal(t, "config", source)

		setCatalogDown(catalog, false)
		rootTickAndReports(t, again, catalog.ticks)
		waitSeedSettled(t, again, "rescue")
		rescue, err := rootProfile(t, again, "rescue")
		require.NoError(t, err)
		assert.Equal(t, provider.SelectionFollowing, rescue.SelectionMode)
		assert.Equal(t, "claude-sonnet-5-5", rescue.Model)
		assert.Equal(t, []string{"Read", "Grep"}, rescue.AllowedTools)
		_, pending = rootPendingProfile(t, again, "rescue")
		assert.False(t, pending)
	})
}

func appendConfig(t *testing.T, configPath, block string) {
	t.Helper()
	raw, err := os.ReadFile(configPath)
	require.NoError(t, err)
	merged := strings.TrimRight(string(raw), "\n") + "\n" + block
	require.NoError(t, os.WriteFile(configPath, []byte(merged), 0o600))
}

// A failure while recording the bundled aliases aborts startup with the usual
// seeding error, and the failed transaction leaves no record or journal entry
// behind. This keeps the enqueuer on startWork's real error path.
func TestBundledDefaultProfiles_StartFailsWhenEnqueueFails(t *testing.T) {
	configPath := prepareRootDB(t, "", false, func(t *testing.T, db *sql.DB) {
		_, err := db.Exec(`CREATE TRIGGER fault_default_seed BEFORE INSERT ON profile_default_seed
			BEGIN SELECT RAISE(ABORT, 'injected enqueue fault'); END;`)
		require.NoError(t, err)
	})
	t.Setenv("ARBITRON_SAMPLES_SEED", "false")
	useFakeClaude(t)
	useFakeCodex(t, "gpt-6.1-sol", "gpt-6.2-sol")
	ctx := context.Background()
	ds, err := initDomainWithModelDependencies(ctx, configPath, (&shippedCatalog{}).deps())
	require.NoError(t, err)
	t.Cleanup(func() { ds.Close(ctx) })

	err = ds.Start(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "seeding profiles")
	assert.Contains(t, err.Error(), "injected enqueue fault")

	var records, pending, marker int
	require.NoError(t, ds.db.QueryRow(`SELECT COUNT(*) FROM profile_default_seed`).Scan(&records))
	require.NoError(t, ds.db.QueryRow(`SELECT COUNT(*) FROM profile_seed_pending`).Scan(&pending))
	require.NoError(t, ds.db.QueryRow(`SELECT COUNT(*) FROM profile_seed_state`).Scan(&marker))
	assert.Zero(t, records, "the aborted enqueue leaves no per-alias record")
	assert.Zero(t, pending, "the aborted enqueue leaves no pending seed")
	assert.Zero(t, marker, "the enqueuer never touches the snapshot marker")
}
