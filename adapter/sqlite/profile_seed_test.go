package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ReplaceProfileSeed rewrites only an unfinished entry's original; it never
// adds an entry or revives a completed one.
func TestReplaceProfileSeedRewritesOnlyUnfinishedEntries(t *testing.T) {
	ctx := context.Background()
	repo := NewProfileRepo(setupTestDB(t).DB)
	_, err := repo.PendingProfileSeed(ctx, []provider.Profile{
		{Alias: "default-chat", Kind: provider.ProfileKindChat},
		{Alias: "done", Kind: provider.ProfileKindChat, Model: "claude-sonnet-5-5"},
	})
	require.NoError(t, err)
	require.NoError(t, repo.CompleteProfileSeed(ctx, "done"))

	require.NoError(t, repo.ReplaceProfileSeed(ctx, provider.Profile{Alias: "default-chat", Kind: provider.ProfileKindChat, Model: "claude-sonnet-5-5"}))
	require.NoError(t, repo.ReplaceProfileSeed(ctx, provider.Profile{Alias: "done", Kind: provider.ProfileKindChat, Model: "claude-opus-5-5"}))
	require.NoError(t, repo.ReplaceProfileSeed(ctx, provider.Profile{Alias: "new", Kind: provider.ProfileKindChat, Model: "claude-opus-5-5"}))

	pending, err := repo.PendingProfileSeed(ctx, nil)
	require.NoError(t, err)
	require.Len(t, pending, 1)
	assert.Equal(t, "default-chat", pending[0].Alias)
	assert.Equal(t, "claude-sonnet-5-5", pending[0].Model)
}

// ---------------------------------------------------------------------------
// Bundled default seeds (profile_default_seed)
// ---------------------------------------------------------------------------

// bundledDefault returns a caller-owned copy of the bundled default profile
// for an alias.
func bundledDefault(t *testing.T, alias string) provider.Profile {
	t.Helper()
	for _, p := range provider.BundledDefaults() {
		if p.Alias == alias {
			return p.Clone()
		}
	}
	t.Fatalf("bundled defaults contain no alias %q", alias)
	return provider.Profile{}
}

// configRescue is a config.yaml override for rescue, distinct from the
// bundled one: sonnet instead of opus, a shorter tool list, no effort.
func configRescue() provider.Profile {
	return provider.Profile{
		Alias:         "rescue",
		Kind:          provider.ProfileKindAgent,
		Backend:       "claude-code",
		SelectionMode: provider.SelectionFollowing,
		FollowTarget:  &provider.FollowTarget{Provider: "anthropic", Tier: "sonnet"},
		AllowedTools:  []string{"Read", "Grep"},
	}
}

// configCoder is a config.yaml override for coder, distinct from both the
// bundled sonnet coder and the legacy stock opus one.
func configCoder() provider.Profile {
	return provider.Profile{
		Alias:         "coder",
		Kind:          provider.ProfileKindAgent,
		Backend:       "claude-code",
		SelectionMode: provider.SelectionFollowing,
		FollowTarget:  &provider.FollowTarget{Provider: "anthropic", Tier: "sonnet"},
		AllowedTools:  []string{"Read", "Grep"},
	}
}

// legacyStockCoder is the shipped default coder of the release before the
// bundled-defaults slice: opus tier, before decision 0124 moved coder to
// sonnet.
func legacyStockCoder() provider.Profile {
	return provider.Profile{
		Alias:         "coder",
		Kind:          provider.ProfileKindAgent,
		Backend:       "claude-code",
		SelectionMode: provider.SelectionFollowing,
		FollowTarget:  &provider.FollowTarget{Provider: "anthropic", Tier: "opus"},
		AllowedTools:  []string{"Read", "Write", "Edit", "Grep", "Glob", "Bash"},
	}
}

func followingChat(alias string) provider.Profile {
	return provider.Profile{
		Alias:         alias,
		Kind:          provider.ProfileKindChat,
		SelectionMode: provider.SelectionFollowing,
		FollowTarget:  &provider.FollowTarget{Provider: "anthropic", Tier: "sonnet"},
	}
}

// seedRow reads one profile_default_seed row; configJSON is empty for NULL.
func seedRow(t *testing.T, db *sql.DB, alias string) (source, configJSON, offeredAt string, ok bool) {
	t.Helper()
	var cj sql.NullString
	err := db.QueryRow(`SELECT source, config_json, offered_at FROM profile_default_seed WHERE alias = ?`, alias).Scan(&source, &cj, &offeredAt)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", "", false
	}
	require.NoError(t, err)
	if cj.Valid {
		configJSON = cj.String
	}
	return source, configJSON, offeredAt, true
}

func seedCount(t *testing.T, db *sql.DB, alias string) int {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM profile_default_seed WHERE alias = ?`, alias).Scan(&n))
	return n
}

// pendingRow reads one pending seed with its position and decoded original.
func pendingRow(t *testing.T, db *sql.DB, alias string) (int, provider.Profile, bool) {
	t.Helper()
	var position int
	var body string
	err := db.QueryRow(`SELECT position, profile_json FROM profile_seed_pending WHERE alias = ?`, alias).Scan(&position, &body)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, provider.Profile{}, false
	}
	require.NoError(t, err)
	var p provider.Profile
	require.NoError(t, json.Unmarshal([]byte(body), &p))
	return position, p, true
}

// recordSeed inserts a profile_default_seed row directly, as migration 042's
// backfill and an earlier boot would have left it.
func recordSeed(t *testing.T, db *sql.DB, alias, source string) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO profile_default_seed (alias, offered_at, source) VALUES (?, ?, ?)`,
		alias, time.Now().UTC().Format(time.RFC3339), source)
	require.NoError(t, err)
}

// insertPendingSeed inserts a pending seed row directly, as an earlier
// release's one-time config snapshot would have left it.
func insertPendingSeed(t *testing.T, db *sql.DB, alias string, position int, p provider.Profile) {
	t.Helper()
	body, err := json.Marshal(p)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO profile_seed_pending (alias, position, profile_json) VALUES (?, ?, ?)`, alias, position, string(body))
	require.NoError(t, err)
}

func markerCount(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM profile_seed_state`).Scan(&n))
	return n
}

func TestEnqueueDefaultSeeds(t *testing.T) {
	ctx := context.Background()

	t.Run("new alias on an empty store is recorded and enqueued as bundled", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		rescue := bundledDefault(t, "rescue")
		enqueued, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{rescue}, nil, nil)
		require.NoError(t, err)
		assert.Equal(t, []string{"rescue"}, enqueued)
		source, _, _, ok := seedRow(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, "bundled", source)
		position, pending, ok := pendingRow(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, 0, position)
		assert.Equal(t, rescue, pending)
	})

	t.Run("already recorded alias is neither enqueued nor re-recorded", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		rescue := bundledDefault(t, "rescue")
		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{rescue}, nil, nil)
		require.NoError(t, err)
		_, _, offeredAt, ok := seedRow(t, db.DB, "rescue")
		require.True(t, ok)
		// Also after its profile is deleted.
		require.NoError(t, repo.Create(ctx, rescue))
		stored, err := repo.Get(ctx, "rescue")
		require.NoError(t, err)
		require.NoError(t, repo.DeleteExpected(ctx, stored))
		enqueued, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{rescue}, nil, nil)
		require.NoError(t, err)
		assert.Empty(t, enqueued)
		_, _, offeredAtAgain, ok := seedRow(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, offeredAt, offeredAtAgain)
		_, _, ok = pendingRow(t, db.DB, "rescue")
		assert.False(t, ok)
	})

	t.Run("alias with a stored profile is recorded without enqueue", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		rescue := bundledDefault(t, "rescue")
		stored := rescue
		stored.Model = "claude-opus-5-5"
		require.NoError(t, repo.Create(ctx, stored))
		enqueued, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{rescue}, nil, nil)
		require.NoError(t, err)
		assert.Empty(t, enqueued)
		source, _, _, ok := seedRow(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, "", source)
		_, _, ok = pendingRow(t, db.DB, "rescue")
		assert.False(t, ok)
		got, err := repo.Get(ctx, "rescue")
		require.NoError(t, err)
		assert.Equal(t, "claude-opus-5-5", got.Model)
		assert.Equal(t, rescue.Effort, got.Effort)
		assert.Equal(t, rescue.AllowedTools, got.AllowedTools)
	})

	t.Run("config candidate is enqueued instead of the bundled one", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		rescue := bundledDefault(t, "rescue")
		cfg := configRescue()
		enqueued, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{rescue}, []provider.Profile{cfg}, nil)
		require.NoError(t, err)
		assert.Equal(t, []string{"rescue"}, enqueued)
		source, _, _, ok := seedRow(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, "config", source)
		_, pending, ok := pendingRow(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, cfg, pending)
	})

	t.Run("already pending alias stays pending once", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		rescue := bundledDefault(t, "rescue")
		original := provider.Profile{Alias: "rescue", Kind: provider.ProfileKindAgent, Backend: "claude-code", SelectionMode: provider.SelectionPinned, Model: "claude-opus-4-8"}
		insertPendingSeed(t, db.DB, "rescue", 5, original)
		enqueued, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{rescue}, nil, nil)
		require.NoError(t, err)
		assert.Empty(t, enqueued)
		source, _, _, ok := seedRow(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, "", source)
		position, pending, ok := pendingRow(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, 5, position)
		assert.Equal(t, original, pending)
	})

	t.Run("never creates the profile_seed_state marker", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		rescue := bundledDefault(t, "rescue")
		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{rescue}, []provider.Profile{configRescue()}, nil)
		require.NoError(t, err)
		assert.Zero(t, markerCount(t, db.DB))
	})

	t.Run("config_json is set for a defined alias and reset to NULL", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		rescue := bundledDefault(t, "rescue")
		cfg := configRescue()
		body, err := json.Marshal(cfg)
		require.NoError(t, err)
		_, err = repo.EnqueueDefaultSeeds(ctx, []provider.Profile{rescue}, []provider.Profile{cfg}, nil)
		require.NoError(t, err)
		_, configJSON, _, ok := seedRow(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, string(body), configJSON)
		// A later boot whose config does not define the alias resets it to NULL.
		_, err = repo.EnqueueDefaultSeeds(ctx, []provider.Profile{rescue}, nil, nil)
		require.NoError(t, err)
		_, configJSON, _, ok = seedRow(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Empty(t, configJSON)
	})
}

func TestEnqueueDefaultSeedsConfigReplacesPendingBundled(t *testing.T) {
	ctx := context.Background()

	t.Run("pending bundled row rewritten by a later config candidate", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		rescue := bundledDefault(t, "rescue")
		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{rescue}, nil, nil)
		require.NoError(t, err)
		cfg := configRescue()
		replaced, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{rescue}, []provider.Profile{cfg}, nil)
		require.NoError(t, err)
		assert.Equal(t, []string{"rescue"}, replaced)
		position, pending, ok := pendingRow(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, 0, position)
		assert.Equal(t, cfg, pending)
		source, _, _, ok := seedRow(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, "config", source)
	})

	t.Run("pending config row not rewritten by a different config candidate", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		rescue := bundledDefault(t, "rescue")
		cfg := configRescue()
		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{rescue}, []provider.Profile{cfg}, nil)
		require.NoError(t, err)
		edited := configRescue()
		edited.FollowTarget.Tier = "opus"
		replaced, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{rescue}, []provider.Profile{edited}, nil)
		require.NoError(t, err)
		assert.Empty(t, replaced)
		_, pending, ok := pendingRow(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, cfg, pending)
		source, _, _, ok := seedRow(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, "config", source)
	})

	t.Run("pending legacy row with its own profile is not rewritten", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		rescue := bundledDefault(t, "rescue")
		original := configRescue()
		original.FollowTarget.Tier = "haiku" // explicitly not the stock default
		insertPendingSeed(t, db.DB, "rescue", 2, original)
		recordSeed(t, db.DB, "rescue", "")
		stock := bundledDefault(t, "rescue")
		replaced, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{rescue}, []provider.Profile{configRescue()}, []provider.Profile{stock})
		require.NoError(t, err)
		assert.Empty(t, replaced)
		position, pending, ok := pendingRow(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, 2, position)
		assert.Equal(t, original, pending)
		source, _, _, ok := seedRow(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, "", source)
	})

	t.Run("no pending row: nothing is inserted", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		rescue := bundledDefault(t, "rescue")
		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{rescue}, nil, nil)
		require.NoError(t, err)
		require.NoError(t, repo.CompleteProfileSeed(ctx, "rescue"))
		replaced, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{rescue}, []provider.Profile{configRescue()}, nil)
		require.NoError(t, err)
		assert.Empty(t, replaced)
		_, _, ok := pendingRow(t, db.DB, "rescue")
		assert.False(t, ok)
		source, _, _, ok := seedRow(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, "bundled", source)
	})
}

func TestEnqueueDefaultSeedsLegacyStockRow(t *testing.T) {
	ctx := context.Background()
	coder := bundledDefault(t, "coder")
	stock := legacyStockCoder()
	cfgCoder := configCoder()

	setup := func(t *testing.T, pending provider.Profile) (testDB, *ProfileRepo) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		insertPendingSeed(t, db.DB, "coder", 0, pending)
		recordSeed(t, db.DB, "coder", "")
		return db, repo
	}

	t.Run("stock row replaced by the config candidate", func(t *testing.T) {
		db, repo := setup(t, stock)
		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{coder}, []provider.Profile{cfgCoder}, []provider.Profile{stock})
		require.NoError(t, err)
		position, pending, ok := pendingRow(t, db.DB, "coder")
		require.True(t, ok)
		assert.Equal(t, 0, position)
		assert.Equal(t, cfgCoder, pending)
		source, _, _, ok := seedRow(t, db.DB, "coder")
		require.True(t, ok)
		assert.Equal(t, "config", source)
	})

	t.Run("stock row without a config candidate becomes the bundled one", func(t *testing.T) {
		db, repo := setup(t, stock)
		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{coder}, nil, []provider.Profile{stock})
		require.NoError(t, err)
		position, pending, ok := pendingRow(t, db.DB, "coder")
		require.True(t, ok)
		assert.Equal(t, 0, position)
		assert.Equal(t, coder, pending)
		source, _, _, ok := seedRow(t, db.DB, "coder")
		require.True(t, ok)
		assert.Equal(t, "bundled", source)
	})

	t.Run("row differing from the stock entry is left alone", func(t *testing.T) {
		explicit := stock
		explicit.FollowTarget = &provider.FollowTarget{Provider: "anthropic", Tier: "sonnet"}
		db, repo := setup(t, explicit)
		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{coder}, []provider.Profile{cfgCoder}, []provider.Profile{stock})
		require.NoError(t, err)
		_, pending, ok := pendingRow(t, db.DB, "coder")
		require.True(t, ok)
		assert.Equal(t, explicit, pending)
		source, _, _, ok := seedRow(t, db.DB, "coder")
		require.True(t, ok)
		assert.Equal(t, "", source)
	})

	t.Run("stored coder profile keeps the pending stock row", func(t *testing.T) {
		db, repo := setup(t, stock)
		stored := provider.Profile{Alias: "coder", Kind: provider.ProfileKindAgent, Backend: "claude-code", SelectionMode: provider.SelectionPinned, Model: "claude-opus-4-8"}
		require.NoError(t, repo.Create(ctx, stored))
		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{coder}, []provider.Profile{cfgCoder}, []provider.Profile{stock})
		require.NoError(t, err)
		_, pending, ok := pendingRow(t, db.DB, "coder")
		require.True(t, ok)
		assert.Equal(t, stock, pending)
		source, _, _, ok := seedRow(t, db.DB, "coder")
		require.True(t, ok)
		assert.Equal(t, "", source)
		got, err := repo.Get(ctx, "coder")
		require.NoError(t, err)
		assert.Equal(t, stored.Model, got.Model)
	})
}

// TestDefaultSeedWritesAreAtomic injects a test-only trigger that aborts one
// write of each two-write pair; the transaction must leave BOTH tables exactly
// as they were.
func TestDefaultSeedWritesAreAtomic(t *testing.T) {
	ctx := context.Background()

	// snapshot serializes both seed tables (ordered) for exact comparison.
	snapshot := func(t *testing.T, db *sql.DB) string {
		t.Helper()
		var b strings.Builder
		rows, err := db.Query(`SELECT alias, position, profile_json FROM profile_seed_pending ORDER BY alias`)
		require.NoError(t, err)
		for rows.Next() {
			var alias, body string
			var position int
			require.NoError(t, rows.Scan(&alias, &position, &body))
			fmt.Fprintf(&b, "pending %s %d %s\n", alias, position, body)
		}
		require.NoError(t, rows.Err())
		require.NoError(t, rows.Close())
		rows, err = db.Query(`SELECT alias, source, config_json, offered_at FROM profile_default_seed ORDER BY alias`)
		require.NoError(t, err)
		for rows.Next() {
			var alias, source string
			var config sql.NullString
			var offeredAt string
			require.NoError(t, rows.Scan(&alias, &source, &config, &offeredAt))
			fmt.Fprintf(&b, "seed %s %q %v %s\n", alias, source, config, offeredAt)
		}
		require.NoError(t, rows.Err())
		require.NoError(t, rows.Close())
		return b.String()
	}

	inject := func(t *testing.T, db *sql.DB, trigger string) {
		t.Helper()
		_, err := db.Exec(trigger)
		require.NoError(t, err)
		t.Cleanup(func() { _, _ = db.Exec(`DROP TRIGGER f`) })
	}

	aProfile := followingChat("a")
	rescue := bundledDefault(t, "rescue")
	invalidRescue := provider.Profile{Alias: "rescue", Kind: provider.ProfileKindAgent, Backend: "claude-code", SelectionMode: provider.SelectionPinned}

	// First offer of a new alias: record insert + pending insert.
	t.Run("first offer faults the record insert", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		before := snapshot(t, db.DB)
		inject(t, db.DB, `CREATE TRIGGER f BEFORE INSERT ON profile_default_seed WHEN NEW.alias = 'a' BEGIN SELECT RAISE(ABORT, 'injected'); END;`)
		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{aProfile}, nil, nil)
		require.Error(t, err)
		assert.Equal(t, before, snapshot(t, db.DB))
		assert.Zero(t, seedCount(t, db.DB, "a"))
		_, _, ok := pendingRow(t, db.DB, "a")
		assert.False(t, ok)
		_, err = db.DB.Exec(`DROP TRIGGER f`)
		require.NoError(t, err)
		enqueued, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{aProfile}, nil, nil)
		require.NoError(t, err)
		assert.Equal(t, []string{"a"}, enqueued)
		source, _, _, ok := seedRow(t, db.DB, "a")
		require.True(t, ok)
		assert.Equal(t, "bundled", source)
	})

	t.Run("first offer faults the pending insert", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		before := snapshot(t, db.DB)
		inject(t, db.DB, `CREATE TRIGGER f BEFORE INSERT ON profile_seed_pending WHEN NEW.alias = 'a' BEGIN SELECT RAISE(ABORT, 'injected'); END;`)
		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{aProfile}, nil, nil)
		require.Error(t, err)
		assert.Equal(t, before, snapshot(t, db.DB))
		assert.Zero(t, seedCount(t, db.DB, "a"))
		_, _, ok := pendingRow(t, db.DB, "a")
		assert.False(t, ok)
		_, err = db.DB.Exec(`DROP TRIGGER f`)
		require.NoError(t, err)
		enqueued, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{aProfile}, nil, nil)
		require.NoError(t, err)
		assert.Equal(t, []string{"a"}, enqueued)
		source, _, _, ok := seedRow(t, db.DB, "a")
		require.True(t, ok)
		assert.Equal(t, "bundled", source)
	})

	// ReplaceProfileSeed repairing an invalid pending rescue from the
	// bundled list: pending rewrite + source transition '' -> 'bundled'.
	repairSetup := func(t *testing.T) (testDB, *ProfileRepo) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		insertPendingSeed(t, db.DB, "rescue", 0, invalidRescue)
		recordSeed(t, db.DB, "rescue", "")
		return db, repo
	}

	t.Run("repair faults the pending rewrite", func(t *testing.T) {
		db, repo := repairSetup(t)
		before := snapshot(t, db.DB)
		inject(t, db.DB, `CREATE TRIGGER f BEFORE UPDATE ON profile_seed_pending WHEN NEW.alias = 'rescue' BEGIN SELECT RAISE(ABORT, 'injected'); END;`)
		require.Error(t, repo.ReplaceProfileSeed(ctx, rescue))
		assert.Equal(t, before, snapshot(t, db.DB))
		_, pending, ok := pendingRow(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, invalidRescue, pending)
		source, _, _, ok := seedRow(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, "", source)
	})

	t.Run("repair faults the source transition", func(t *testing.T) {
		db, repo := repairSetup(t)
		before := snapshot(t, db.DB)
		inject(t, db.DB, `CREATE TRIGGER f BEFORE UPDATE OF source ON profile_default_seed WHEN OLD.source = '' AND NEW.source = 'bundled' BEGIN SELECT RAISE(ABORT, 'injected'); END;`)
		require.Error(t, repo.ReplaceProfileSeed(ctx, rescue))
		assert.Equal(t, before, snapshot(t, db.DB))
		_, pending, ok := pendingRow(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, invalidRescue, pending)
		source, _, _, ok := seedRow(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, "", source)
	})

	// The config-replaces-pending-bundled step for rescue: pending rewrite +
	// source transition 'bundled' -> 'config'.
	bundledSetup := func(t *testing.T) (testDB, *ProfileRepo) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		insertPendingSeed(t, db.DB, "rescue", 0, rescue)
		recordSeed(t, db.DB, "rescue", "bundled")
		return db, repo
	}

	t.Run("config override faults the pending rewrite", func(t *testing.T) {
		db, repo := bundledSetup(t)
		before := snapshot(t, db.DB)
		inject(t, db.DB, `CREATE TRIGGER f BEFORE UPDATE ON profile_seed_pending WHEN NEW.alias = 'rescue' BEGIN SELECT RAISE(ABORT, 'injected'); END;`)
		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{rescue}, []provider.Profile{configRescue()}, nil)
		require.Error(t, err)
		assert.Equal(t, before, snapshot(t, db.DB))
		_, pending, ok := pendingRow(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, rescue, pending)
		source, _, _, ok := seedRow(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, "bundled", source)
	})

	t.Run("config override faults the source transition", func(t *testing.T) {
		db, repo := bundledSetup(t)
		before := snapshot(t, db.DB)
		inject(t, db.DB, `CREATE TRIGGER f BEFORE UPDATE OF source ON profile_default_seed WHEN OLD.source = 'bundled' AND NEW.source = 'config' BEGIN SELECT RAISE(ABORT, 'injected'); END;`)
		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{rescue}, []provider.Profile{configRescue()}, nil)
		require.Error(t, err)
		assert.Equal(t, before, snapshot(t, db.DB))
		_, pending, ok := pendingRow(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, rescue, pending)
		source, _, _, ok := seedRow(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, "bundled", source)
	})

	// The legacy-stock conversion of a pending coder equal to its stock
	// default: pending rewrite + source transition '' -> 'bundled' or
	// '' -> 'config', once per destination.
	stockSetup := func(t *testing.T) (testDB, *ProfileRepo) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		insertPendingSeed(t, db.DB, "coder", 0, legacyStockCoder())
		recordSeed(t, db.DB, "coder", "")
		return db, repo
	}
	coder := bundledDefault(t, "coder")
	stock := legacyStockCoder()

	assertStockSurvives := func(t *testing.T, db *sql.DB) {
		t.Helper()
		_, pending, ok := pendingRow(t, db, "coder")
		require.True(t, ok)
		assert.Equal(t, legacyStockCoder(), pending)
		source, _, _, ok := seedRow(t, db, "coder")
		require.True(t, ok)
		assert.Equal(t, "", source)
	}

	t.Run("legacy conversion faults the pending rewrite (bundled)", func(t *testing.T) {
		db, repo := stockSetup(t)
		before := snapshot(t, db.DB)
		inject(t, db.DB, `CREATE TRIGGER f BEFORE UPDATE ON profile_seed_pending WHEN NEW.alias = 'coder' BEGIN SELECT RAISE(ABORT, 'injected'); END;`)
		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{coder}, nil, []provider.Profile{stock})
		require.Error(t, err)
		assert.Equal(t, before, snapshot(t, db.DB))
		assertStockSurvives(t, db.DB)
	})

	t.Run("legacy conversion faults the source transition (bundled)", func(t *testing.T) {
		db, repo := stockSetup(t)
		before := snapshot(t, db.DB)
		inject(t, db.DB, `CREATE TRIGGER f BEFORE UPDATE OF source ON profile_default_seed WHEN OLD.source = '' AND NEW.source = 'bundled' BEGIN SELECT RAISE(ABORT, 'injected'); END;`)
		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{coder}, nil, []provider.Profile{stock})
		require.Error(t, err)
		assert.Equal(t, before, snapshot(t, db.DB))
		assertStockSurvives(t, db.DB)
	})

	t.Run("legacy conversion faults the pending rewrite (config)", func(t *testing.T) {
		db, repo := stockSetup(t)
		before := snapshot(t, db.DB)
		inject(t, db.DB, `CREATE TRIGGER f BEFORE UPDATE ON profile_seed_pending WHEN NEW.alias = 'coder' BEGIN SELECT RAISE(ABORT, 'injected'); END;`)
		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{coder}, []provider.Profile{configCoder()}, []provider.Profile{stock})
		require.Error(t, err)
		assert.Equal(t, before, snapshot(t, db.DB))
		assertStockSurvives(t, db.DB)
	})

	t.Run("legacy conversion faults the source transition (config)", func(t *testing.T) {
		db, repo := stockSetup(t)
		before := snapshot(t, db.DB)
		inject(t, db.DB, `CREATE TRIGGER f BEFORE UPDATE OF source ON profile_default_seed WHEN OLD.source = '' AND NEW.source = 'config' BEGIN SELECT RAISE(ABORT, 'injected'); END;`)
		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{coder}, []provider.Profile{configCoder()}, []provider.Profile{stock})
		require.Error(t, err)
		assert.Equal(t, before, snapshot(t, db.DB))
		assertStockSurvives(t, db.DB)
	})
}

func TestFrozenPendingSeeds(t *testing.T) {
	ctx := context.Background()

	frozenSetup := func(t *testing.T, original provider.Profile, source string, record bool) []string {
		t.Helper()
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		insertPendingSeed(t, db.DB, original.Alias, 0, original)
		if record {
			recordSeed(t, db.DB, original.Alias, source)
		}
		frozen, err := repo.FrozenPendingSeeds(ctx)
		require.NoError(t, err)
		return frozen
	}

	t.Run("config source is returned", func(t *testing.T) {
		assert.Equal(t, []string{"rescue"}, frozenSetup(t, bundledDefault(t, "rescue"), "config", true))
	})

	t.Run("empty source is returned", func(t *testing.T) {
		assert.Equal(t, []string{"rescue"}, frozenSetup(t, bundledDefault(t, "rescue"), "", true))
	})

	t.Run("bundled source is not returned", func(t *testing.T) {
		assert.Empty(t, frozenSetup(t, bundledDefault(t, "rescue"), "bundled", true))
	})

	t.Run("alias without a record row is not returned", func(t *testing.T) {
		assert.Empty(t, frozenSetup(t, bundledDefault(t, "rescue"), "config", false))
	})

	t.Run("pinned original with empty model is not returned", func(t *testing.T) {
		pinned := provider.Profile{Alias: "rescue", Kind: provider.ProfileKindAgent, Backend: "claude-code", SelectionMode: provider.SelectionPinned}
		assert.Empty(t, frozenSetup(t, pinned, "config", true))
	})

	t.Run("pinned original with model sonnet is not returned", func(t *testing.T) {
		pinned := provider.Profile{Alias: "rescue", Kind: provider.ProfileKindAgent, Backend: "claude-code", SelectionMode: provider.SelectionPinned, Model: "sonnet"}
		assert.Empty(t, frozenSetup(t, pinned, "config", true))
	})

	t.Run("pinned original with a full model id is not returned", func(t *testing.T) {
		pinned := provider.Profile{Alias: "rescue", Kind: provider.ProfileKindAgent, Backend: "claude-code", SelectionMode: provider.SelectionPinned, Model: "claude-sonnet-4-5-20250929"}
		assert.Empty(t, frozenSetup(t, pinned, "config", true))
	})

	t.Run("pinned original with a follow target is not returned", func(t *testing.T) {
		invalid := provider.Profile{Alias: "rescue", Kind: provider.ProfileKindAgent, SelectionMode: provider.SelectionPinned, Model: "claude-sonnet-4-5", FollowTarget: &provider.FollowTarget{Provider: "anthropic", Tier: "sonnet"}}
		assert.Empty(t, frozenSetup(t, invalid, "config", true))
	})

	t.Run("following original without a follow target is not returned", func(t *testing.T) {
		invalid := provider.Profile{Alias: "rescue", Kind: provider.ProfileKindAgent, SelectionMode: provider.SelectionFollowing}
		assert.Empty(t, frozenSetup(t, invalid, "config", true))
	})

	t.Run("alias without a pending row is not returned", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		recordSeed(t, db.DB, "rescue", "config")
		require.NoError(t, repo.Create(ctx, provider.Profile{Alias: "rescue", Kind: provider.ProfileKindChat, SelectionMode: provider.SelectionPinned, Model: "claude-sonnet-4-5"}))
		recordSeed(t, db.DB, "toil", "config") // no profile stored for it either
		frozen, err := repo.FrozenPendingSeeds(ctx)
		require.NoError(t, err)
		assert.Empty(t, frozen)
	})
}

func TestEnqueueDefaultSeedsFirstConfigCandidateWins(t *testing.T) {
	ctx := context.Background()
	a := followingChat("a")
	x := provider.Profile{Alias: "a", Kind: provider.ProfileKindChat, SelectionMode: provider.SelectionPinned, Model: "model-x"}
	y := provider.Profile{Alias: "a", Kind: provider.ProfileKindChat, SelectionMode: provider.SelectionPinned, Model: "model-y"}

	t.Run("first offer seeds the first candidate", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{a}, []provider.Profile{x, y}, nil)
		require.NoError(t, err)
		_, pending, ok := pendingRow(t, db.DB, "a")
		require.True(t, ok)
		assert.Equal(t, "model-x", pending.Model)
	})

	t.Run("pending bundled row is replaced by the first candidate", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{a}, nil, nil)
		require.NoError(t, err)
		_, err = repo.EnqueueDefaultSeeds(ctx, []provider.Profile{a}, []provider.Profile{x, y}, nil)
		require.NoError(t, err)
		_, pending, ok := pendingRow(t, db.DB, "a")
		require.True(t, ok)
		assert.Equal(t, "model-x", pending.Model)
	})
}

func TestReplaceProfileSeedRecordsSource(t *testing.T) {
	ctx := context.Background()
	rescue := bundledDefault(t, "rescue")
	invalidRescue := provider.Profile{Alias: "rescue", Kind: provider.ProfileKindAgent, Backend: "claude-code", SelectionMode: provider.SelectionPinned}

	t.Run("bundled repair, then config override", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		insertPendingSeed(t, db.DB, "rescue", 0, invalidRescue)
		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{rescue}, nil, nil)
		require.NoError(t, err)
		require.NoError(t, repo.ReplaceProfileSeed(ctx, rescue))
		_, pending, ok := pendingRow(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, rescue, pending)
		source, _, _, ok := seedRow(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, "bundled", source)
		// A later boot whose config defines rescue replaces the pending row.
		cfg := configRescue()
		_, err = repo.EnqueueDefaultSeeds(ctx, []provider.Profile{rescue}, []provider.Profile{cfg}, nil)
		require.NoError(t, err)
		_, pending, ok = pendingRow(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, cfg, pending)
		source, _, _, ok = seedRow(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, "config", source)
	})

	t.Run("identical config repair records config and blocks a later rewrite", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		insertPendingSeed(t, db.DB, "rescue", 0, invalidRescue)
		identical := rescue
		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{rescue}, []provider.Profile{identical}, nil)
		require.NoError(t, err)
		require.NoError(t, repo.ReplaceProfileSeed(ctx, identical))
		source, _, _, ok := seedRow(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, "config", source)
		different := configRescue()
		_, err = repo.EnqueueDefaultSeeds(ctx, []provider.Profile{rescue}, []provider.Profile{different}, nil)
		require.NoError(t, err)
		_, pending, ok := pendingRow(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, identical, pending)
		source, _, _, ok = seedRow(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, "config", source)
	})

	t.Run("unrecorded alias is rewritten without a record row", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		insertPendingSeed(t, db.DB, "rescue", 0, invalidRescue)
		require.NoError(t, repo.ReplaceProfileSeed(ctx, rescue))
		_, pending, ok := pendingRow(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, rescue, pending)
		assert.Zero(t, seedCount(t, db.DB, "rescue"))
	})
}

func TestPendingProfileSeedSkipsRecordedAliases(t *testing.T) {
	ctx := context.Background()
	a := followingChat("a")
	b := followingChat("b")
	c := followingChat("c")

	t.Run("recorded alias skipped, unrecorded snapshotted", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		recordSeed(t, db.DB, "a", "bundled")
		pending, err := repo.PendingProfileSeed(ctx, []provider.Profile{a, b})
		require.NoError(t, err)
		require.Len(t, pending, 1)
		assert.Equal(t, b, pending[0])
		assert.Equal(t, 1, markerCount(t, db.DB))
		position, stored, ok := pendingRow(t, db.DB, "b")
		require.True(t, ok)
		assert.Equal(t, 0, position)
		assert.Equal(t, b, stored)
		_, _, ok = pendingRow(t, db.DB, "a")
		assert.False(t, ok)
	})

	t.Run("marker already set adds nothing", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		_, err := db.DB.Exec(`INSERT INTO profile_seed_state (id) VALUES (1)`)
		require.NoError(t, err)
		pending, err := repo.PendingProfileSeed(ctx, []provider.Profile{b})
		require.NoError(t, err)
		assert.Empty(t, pending)
		var n int
		require.NoError(t, db.DB.QueryRow(`SELECT COUNT(*) FROM profile_seed_pending`).Scan(&n))
		assert.Zero(t, n)
	})

	t.Run("all candidates recorded leaves the snapshot open", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		recordSeed(t, db.DB, "a", "bundled")
		pending, err := repo.PendingProfileSeed(ctx, []provider.Profile{a})
		require.NoError(t, err)
		assert.Empty(t, pending)
		assert.Zero(t, markerCount(t, db.DB))
		// A later boot with an unrecorded candidate still snapshots it.
		pending, err = repo.PendingProfileSeed(ctx, []provider.Profile{a, c})
		require.NoError(t, err)
		require.Len(t, pending, 1)
		assert.Equal(t, "c", pending[0].Alias)
		assert.Equal(t, 1, markerCount(t, db.DB))
	})

	t.Run("stored profile writes the marker with recorded candidates", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		require.NoError(t, repo.Create(ctx, provider.Profile{Alias: "worker", Kind: provider.ProfileKindChat, SelectionMode: provider.SelectionPinned, Model: "claude-sonnet-4-5"}))
		recordSeed(t, db.DB, "a", "bundled")
		pending, err := repo.PendingProfileSeed(ctx, []provider.Profile{a})
		require.NoError(t, err)
		assert.Empty(t, pending)
		assert.Equal(t, 1, markerCount(t, db.DB))
	})

	t.Run("mixed queue order survives a reopen", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "seed.db")
		db, err := Open(path)
		require.NoError(t, err)
		require.NoError(t, RunMigrations(db))
		repo := NewProfileRepo(db)
		x := followingChat("x")
		y := followingChat("y")
		c := followingChat("c")
		d := followingChat("d")
		_, err = repo.EnqueueDefaultSeeds(ctx, []provider.Profile{x, y}, nil, nil)
		require.NoError(t, err)
		_, err = repo.PendingProfileSeed(ctx, []provider.Profile{x, y, c, d})
		require.NoError(t, err)
		require.NoError(t, db.Close())
		db, err = Open(path)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		repo = NewProfileRepo(db)
		pending, err := repo.PendingProfileSeed(ctx, nil)
		require.NoError(t, err)
		require.Len(t, pending, 4)
		assert.Equal(t, []string{"x", "y", "c", "d"}, []string{pending[0].Alias, pending[1].Alias, pending[2].Alias, pending[3].Alias})
		positions := map[int]bool{}
		for _, p := range pending {
			position, _, ok := pendingRow(t, db, p.Alias)
			require.True(t, ok)
			assert.False(t, positions[position], "positions must be distinct")
			positions[position] = true
		}
	})
}

func TestDeleteClearsPendingSeed(t *testing.T) {
	ctx := context.Background()

	t.Run("recorded alias: delete clears the pending seed", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		rescue := bundledDefault(t, "rescue")
		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{rescue}, nil, nil)
		require.NoError(t, err)
		stored := rescue
		stored.Model = "claude-opus-5-5"
		require.NoError(t, repo.Create(ctx, stored))
		got, err := repo.Get(ctx, "rescue")
		require.NoError(t, err)
		require.NoError(t, repo.DeleteExpected(ctx, got))
		pending, err := repo.PendingProfileSeed(ctx, nil)
		require.NoError(t, err)
		assert.Empty(t, pending)
	})

	t.Run("config-only alias: delete keeps the pending seed", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		extra := provider.Profile{Alias: "extra", Kind: provider.ProfileKindChat, SelectionMode: provider.SelectionPinned, Model: "claude-sonnet-4-5"}
		insertPendingSeed(t, db.DB, "extra", 0, extra)
		require.NoError(t, repo.Create(ctx, extra))
		got, err := repo.Get(ctx, "extra")
		require.NoError(t, err)
		require.NoError(t, repo.DeleteExpected(ctx, got))
		pending, err := repo.PendingProfileSeed(ctx, nil)
		require.NoError(t, err)
		require.Len(t, pending, 1)
		assert.Equal(t, "extra", pending[0].Alias)
	})
}

func TestMigration042BackfillsLegacyDefaults(t *testing.T) {
	ctx := context.Background()
	// buildPre042 applies every shipped up migration before 042, the way an
	// upgraded database looks to this release.
	buildPre042 := func(t *testing.T) *sql.DB {
		t.Helper()
		db, err := Open(":memory:")
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		_, err = db.Exec(`CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY)`)
		require.NoError(t, err)
		files, err := migrationsFS.ReadDir("migrations")
		require.NoError(t, err)
		for _, file := range files {
			name := file.Name()
			if !strings.HasSuffix(name, ".up.sql") {
				continue
			}
			var version int
			_, err = fmt.Sscanf(name, "%d_", &version)
			require.NoError(t, err)
			if version >= 42 {
				continue
			}
			raw, err := migrationsFS.ReadFile("migrations/" + name)
			require.NoError(t, err)
			_, err = db.Exec(string(raw))
			require.NoError(t, err)
			_, err = db.Exec(`INSERT INTO schema_migrations(version) VALUES(?)`, version)
			require.NoError(t, err)
		}
		return db
	}
	pinned := func(alias string) provider.Profile {
		return provider.Profile{Alias: alias, Kind: provider.ProfileKindChat, SelectionMode: provider.SelectionPinned, Model: "claude-sonnet-4-5"}
	}

	t.Run("upgraded database records exactly the stored legacy aliases", func(t *testing.T) {
		db := buildPre042(t)
		_, err := db.Exec(`INSERT INTO profile_seed_state (id) VALUES (1)`)
		require.NoError(t, err)
		repo := NewProfileRepo(db)
		for _, alias := range []string{"default-chat", "coder", "planner", "custom"} {
			require.NoError(t, repo.Create(ctx, pinned(alias)))
		}
		require.NoError(t, RunMigrations(db))
		rows, err := db.Query(`SELECT alias, source FROM profile_default_seed ORDER BY alias`)
		require.NoError(t, err)
		var got []string
		for rows.Next() {
			var alias, source string
			require.NoError(t, rows.Scan(&alias, &source))
			got = append(got, alias+"="+source)
		}
		require.NoError(t, rows.Err())
		require.NoError(t, rows.Close())
		// Exactly the stored legacy aliases, as offered with an empty source;
		// not the missing legacy ones, not custom, not rescue or toil.
		assert.Equal(t, []string{"coder=", "default-chat=", "planner="}, got)
	})

	t.Run("database without the marker records nothing", func(t *testing.T) {
		db := buildPre042(t)
		repo := NewProfileRepo(db)
		require.NoError(t, repo.Create(ctx, pinned("coder")))
		require.NoError(t, RunMigrations(db))
		var n int
		require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM profile_default_seed`).Scan(&n))
		assert.Zero(t, n)
	})
}

// ---------------------------------------------------------------------------
// Hardening: edges, bad input and failing dependencies
// ---------------------------------------------------------------------------

// TestEnqueueDefaultSeedsEdges pins the enqueuer's edges and limits that the
// contract implies but the happy-path tests do not reach.
func TestEnqueueDefaultSeedsEdges(t *testing.T) {
	ctx := context.Background()

	t.Run("duplicate bundled alias is offered once with the first payload", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		x := provider.Profile{Alias: "a", Kind: provider.ProfileKindChat, SelectionMode: provider.SelectionPinned, Model: "model-x"}
		y := x
		y.Model = "model-y"
		enqueued, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{x, y}, nil, nil)
		require.NoError(t, err)
		assert.Equal(t, []string{"a"}, enqueued)
		assert.Equal(t, 1, seedCount(t, db.DB, "a"), "the alias is recorded once")
		_, pending, ok := pendingRow(t, db.DB, "a")
		require.True(t, ok)
		assert.Equal(t, "model-x", pending.Model, "the first bundled entry wins, as in the journal")
	})

	t.Run("config-only alias absent from the candidates is untouched", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		original := configRescue()
		original.FollowTarget.Tier = "haiku" // a config snapshot of an earlier release
		insertPendingSeed(t, db.DB, "rescue", 2, original)
		enqueued, err := repo.EnqueueDefaultSeeds(ctx, nil, []provider.Profile{configRescue()}, nil)
		require.NoError(t, err)
		assert.Empty(t, enqueued)
		assert.Zero(t, seedCount(t, db.DB, "rescue"), "an alias absent from the bundled list gets no record row")
		position, pending, ok := pendingRow(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, 2, position)
		assert.Equal(t, original, pending)
	})

	t.Run("new offers continue after the highest existing position", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		// Positions with a gap, as a completed middle row leaves behind.
		insertPendingSeed(t, db.DB, "p", 0, followingChat("p"))
		insertPendingSeed(t, db.DB, "q", 5, followingChat("q"))
		enqueued, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{followingChat("a"), followingChat("b")}, nil, nil)
		require.NoError(t, err)
		assert.Equal(t, []string{"a", "b"}, enqueued)
		positionA, _, ok := pendingRow(t, db.DB, "a")
		require.True(t, ok)
		positionB, _, ok := pendingRow(t, db.DB, "b")
		require.True(t, ok)
		assert.Equal(t, 6, positionA, "offers append after the highest position, not after the row count")
		assert.Equal(t, 7, positionB)
	})

	t.Run("empty inputs are a no-op", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		enqueued, err := repo.EnqueueDefaultSeeds(ctx, nil, nil, nil)
		require.NoError(t, err)
		assert.Empty(t, enqueued)
		var pending, recorded int
		require.NoError(t, db.DB.QueryRow(`SELECT COUNT(*) FROM profile_seed_pending`).Scan(&pending))
		require.NoError(t, db.DB.QueryRow(`SELECT COUNT(*) FROM profile_default_seed`).Scan(&recorded))
		assert.Zero(t, pending)
		assert.Zero(t, recorded)
	})

	t.Run("stock row of an alias absent from the candidates is left alone", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		old := followingChat("old") // a legacy alias the bundled list no longer names
		insertPendingSeed(t, db.DB, "old", 3, old)
		recordSeed(t, db.DB, "old", "")
		enqueued, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{followingChat("a")}, nil, []provider.Profile{old})
		require.NoError(t, err)
		assert.Equal(t, []string{"a"}, enqueued)
		position, pending, ok := pendingRow(t, db.DB, "old")
		require.True(t, ok)
		assert.Equal(t, 3, position)
		assert.Equal(t, old, pending)
		source, _, _, ok := seedRow(t, db.DB, "old")
		require.True(t, ok)
		assert.Equal(t, "", source)
	})

	t.Run("enqueued aliases are returned before the replaced ones", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		rescue := bundledDefault(t, "rescue")
		insertPendingSeed(t, db.DB, "rescue", 0, rescue)
		recordSeed(t, db.DB, "rescue", "bundled")
		offered, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{followingChat("a"), rescue}, []provider.Profile{configRescue()}, nil)
		require.NoError(t, err)
		assert.Equal(t, []string{"a", "rescue"}, offered,
			"the enqueued aliases come first, then the ones whose pending bundled candidate was replaced")
	})
}

// TestFrozenPendingSeedsBadInput pins that a damaged journal never freezes an
// alias and never fails the read: a row that cannot decode, or a selection
// that cannot normalize, is skipped and the well-formed rows are still
// returned.
func TestFrozenPendingSeedsBadInput(t *testing.T) {
	ctx := context.Background()

	// badAndGood journals one damaged rescue row with the given source and one
	// well-formed config-owned toil row, then reads the frozen aliases.
	badAndGood := func(t *testing.T, badBody, badSource string) []string {
		t.Helper()
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		_, err := db.DB.Exec(`INSERT INTO profile_seed_pending (alias, position, profile_json) VALUES ('rescue', 0, ?)`, badBody)
		require.NoError(t, err)
		recordSeed(t, db.DB, "rescue", badSource)
		toil := bundledDefault(t, "toil")
		insertPendingSeed(t, db.DB, "toil", 1, toil)
		recordSeed(t, db.DB, "toil", "config")
		frozen, err := repo.FrozenPendingSeeds(ctx)
		require.NoError(t, err)
		return frozen
	}

	t.Run("empty store returns nothing without an error", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		frozen, err := repo.FrozenPendingSeeds(ctx)
		require.NoError(t, err)
		assert.Empty(t, frozen)
	})

	t.Run("malformed pending JSON is skipped without an error", func(t *testing.T) {
		assert.Equal(t, []string{"toil"}, badAndGood(t, `{"alias":`, "config"))
	})

	t.Run("old-shape row without a selection mode is skipped", func(t *testing.T) {
		// A pending row journaled by a release before selection modes existed.
		assert.Equal(t, []string{"toil"}, badAndGood(t, `{"alias":"rescue","kind":"chat"}`, ""))
	})

	t.Run("following row whose target is not a slug pair is skipped", func(t *testing.T) {
		body, err := json.Marshal(provider.Profile{
			Alias:         "rescue",
			Kind:          provider.ProfileKindChat,
			SelectionMode: provider.SelectionFollowing,
			FollowTarget:  &provider.FollowTarget{Tier: "sonnet"}, // no provider
		})
		require.NoError(t, err)
		assert.Equal(t, []string{"toil"}, badAndGood(t, string(body), "config"))
	})
}

// TestProfileSeedStoreFailingDependencies pins that a dead handle or a
// cancelled context surfaces as an error from every seed-store entry point
// this slice touched, never as a panic or a partial write.
func TestProfileSeedStoreFailingDependencies(t *testing.T) {
	t.Run("closed database returns errors", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "seeds.db")
		db, err := Open(path)
		require.NoError(t, err)
		require.NoError(t, RunMigrations(db))
		repo := NewProfileRepo(db)
		require.NoError(t, db.Close())
		ctx := context.Background()
		_, err = repo.EnqueueDefaultSeeds(ctx, provider.BundledDefaults(), nil, nil)
		assert.Error(t, err)
		_, err = repo.FrozenPendingSeeds(ctx)
		assert.Error(t, err)
		_, err = repo.PendingProfileSeed(ctx, provider.BundledDefaults())
		assert.Error(t, err)
		assert.Error(t, repo.ReplaceProfileSeed(ctx, bundledDefault(t, "rescue")))
	})

	t.Run("cancelled context writes nothing", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := repo.EnqueueDefaultSeeds(ctx, provider.BundledDefaults(), nil, nil)
		assert.ErrorIs(t, err, context.Canceled)
		_, err = repo.FrozenPendingSeeds(ctx)
		assert.ErrorIs(t, err, context.Canceled)
		_, err = repo.PendingProfileSeed(ctx, provider.BundledDefaults())
		assert.ErrorIs(t, err, context.Canceled)
		assert.ErrorIs(t, repo.ReplaceProfileSeed(ctx, bundledDefault(t, "rescue")), context.Canceled)
		var pending, recorded, markers int
		require.NoError(t, db.DB.QueryRow(`SELECT COUNT(*) FROM profile_seed_pending`).Scan(&pending))
		require.NoError(t, db.DB.QueryRow(`SELECT COUNT(*) FROM profile_default_seed`).Scan(&recorded))
		require.NoError(t, db.DB.QueryRow(`SELECT COUNT(*) FROM profile_seed_state`).Scan(&markers))
		assert.Zero(t, pending, "the cancelled offer committed nothing")
		assert.Zero(t, recorded)
		assert.Zero(t, markers)
	})
}

// TestReplaceProfileSeedMissingPendingKeepsRecordSource: a completed alias is
// left alone by a repair, including its record row. Nothing was put into
// profile_seed_pending, so the record's source — what the enqueuer put there —
// must not change.
func TestReplaceProfileSeedMissingPendingKeepsRecordSource(t *testing.T) {
	ctx := context.Background()
	db := setupTestDB(t)
	repo := NewProfileRepo(db.DB)
	cfg := configRescue()
	body, err := json.Marshal(cfg)
	require.NoError(t, err)
	insertPendingSeed(t, db.DB, "rescue", 0, cfg)
	_, err = db.DB.Exec(`INSERT INTO profile_default_seed (alias, offered_at, source, config_json) VALUES ('rescue', ?, 'bundled', ?)`,
		time.Now().UTC().Format(time.RFC3339), string(body))
	require.NoError(t, err)
	// The seed completes: its pending row is gone.
	require.NoError(t, repo.CompleteProfileSeed(ctx, "rescue"))

	// A later repair call for the completed alias must not touch the record.
	require.NoError(t, repo.ReplaceProfileSeed(ctx, cfg))
	_, _, ok := pendingRow(t, db.DB, "rescue")
	assert.False(t, ok, "no pending row is revived")
	source, configJSON, _, ok := seedRow(t, db.DB, "rescue")
	require.True(t, ok)
	assert.Equal(t, "bundled", source, "the record of a completed alias is left alone")
	assert.Equal(t, string(body), configJSON)
}
