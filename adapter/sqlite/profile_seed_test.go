package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/provider"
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
// Helpers for the per-alias record tests.
// ---------------------------------------------------------------------------

func seedFollowingProfile(alias, tier string) provider.Profile {
	return provider.Profile{
		Alias:         alias,
		Kind:          provider.ProfileKindChat,
		SelectionMode: provider.SelectionFollowing,
		FollowTarget:  &provider.FollowTarget{Provider: "anthropic", Tier: tier},
	}
}

func pinnedProfile(alias, model string) provider.Profile {
	return provider.Profile{
		Alias:         alias,
		Kind:          provider.ProfileKindChat,
		SelectionMode: provider.SelectionPinned,
		Model:         model,
	}
}

func mustJSON(t *testing.T, p provider.Profile) string {
	t.Helper()
	raw, err := json.Marshal(p)
	require.NoError(t, err)
	return string(raw)
}

func markerCount(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM profile_seed_state`).Scan(&n))
	return n
}

func pendingCount(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM profile_seed_pending`).Scan(&n))
	return n
}

func recordDefaultSeed(t *testing.T, db *sql.DB, alias, source string) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO profile_default_seed (alias, offered_at, source) VALUES (?, '2026-01-01T00:00:00Z', ?)`, alias, source)
	require.NoError(t, err)
}

func insertPendingSeed(t *testing.T, db *sql.DB, p provider.Profile, position int) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO profile_seed_pending (alias, position, profile_json) VALUES (?, ?, ?)`, p.Alias, position, mustJSON(t, p))
	require.NoError(t, err)
}

func defaultSeedSource(t *testing.T, db *sql.DB, alias string) (string, bool) {
	t.Helper()
	var source string
	err := db.QueryRow(`SELECT source FROM profile_default_seed WHERE alias = ?`, alias).Scan(&source)
	if err == sql.ErrNoRows {
		return "", false
	}
	require.NoError(t, err)
	return source, true
}

func defaultSeedConfigJSON(t *testing.T, db *sql.DB, alias string) (string, bool) {
	t.Helper()
	var config sql.NullString
	err := db.QueryRow(`SELECT config_json FROM profile_default_seed WHERE alias = ?`, alias).Scan(&config)
	if err == sql.ErrNoRows {
		return "", false
	}
	require.NoError(t, err)
	if !config.Valid {
		return "", true
	}
	return config.String, true
}

func pendingPayload(t *testing.T, db *sql.DB, alias string) (string, int, bool) {
	t.Helper()
	var body string
	var position int
	err := db.QueryRow(`SELECT profile_json, position FROM profile_seed_pending WHERE alias = ?`, alias).Scan(&body, &position)
	if err == sql.ErrNoRows {
		return "", 0, false
	}
	require.NoError(t, err)
	return body, position, true
}

// seedRowState is both rows for an alias, read before and after a write so an
// atomicity test can require the pair to be exactly unchanged.
type seedRowState struct {
	HasDefault  bool
	Source      string
	ConfigJSON  sql.NullString
	HasPending  bool
	Position    int
	ProfileJSON string
}

func readSeedRowState(t *testing.T, db *sql.DB, alias string) seedRowState {
	t.Helper()
	var state seedRowState
	var source string
	var config sql.NullString
	err := db.QueryRow(`SELECT source, config_json FROM profile_default_seed WHERE alias = ?`, alias).Scan(&source, &config)
	switch err {
	case nil:
		state.HasDefault, state.Source, state.ConfigJSON = true, source, config
	case sql.ErrNoRows:
	default:
		require.NoError(t, err)
	}
	var body string
	var position int
	err = db.QueryRow(`SELECT profile_json, position FROM profile_seed_pending WHERE alias = ?`, alias).Scan(&body, &position)
	switch err {
	case nil:
		state.HasPending, state.Position, state.ProfileJSON = true, position, body
	case sql.ErrNoRows:
	default:
		require.NoError(t, err)
	}
	return state
}

// ---------------------------------------------------------------------------
// EnqueueDefaultSeeds
// ---------------------------------------------------------------------------

func TestEnqueueDefaultSeeds(t *testing.T) {
	ctx := context.Background()

	t.Run("new alias is recorded bundled and enqueued", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		a, b := seedFollowingProfile("a", "sonnet"), seedFollowingProfile("b", "opus")

		enqueued, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{a, b}, nil, nil)
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"a", "b"}, enqueued)

		for _, p := range []provider.Profile{a, b} {
			source, ok := defaultSeedSource(t, db.DB, p.Alias)
			require.True(t, ok, "%s is recorded", p.Alias)
			assert.Equal(t, "bundled", source)
			body, _, ok := pendingPayload(t, db.DB, p.Alias)
			require.True(t, ok)
			assert.JSONEq(t, mustJSON(t, p), body)
			config, ok := defaultSeedConfigJSON(t, db.DB, p.Alias)
			require.True(t, ok)
			assert.Empty(t, config, "no config candidate means NULL config_json")
		}
		assert.Zero(t, markerCount(t, db.DB))
	})

	t.Run("recorded alias is not enqueued again, even after its profile is deleted", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		a := seedFollowingProfile("a", "sonnet")

		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{a}, nil, nil)
		require.NoError(t, err)
		offeredAt := func() string {
			var at string
			require.NoError(t, db.DB.QueryRow(`SELECT offered_at FROM profile_default_seed WHERE alias = 'a'`).Scan(&at))
			return at
		}()

		require.NoError(t, repo.Create(ctx, provider.Profile{Alias: "a", Kind: provider.ProfileKindChat, Model: "claude-sonnet-5-5"}))
		stored, err := repo.Get(ctx, "a")
		require.NoError(t, err)
		require.NoError(t, repo.DeleteExpected(ctx, stored))

		enqueued, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{a}, nil, nil)
		require.NoError(t, err)
		assert.Empty(t, enqueued)
		source, ok := defaultSeedSource(t, db.DB, "a")
		require.True(t, ok)
		assert.Equal(t, "bundled", source, "the record is not re-recorded")
		_, _, pending := pendingPayload(t, db.DB, "a")
		assert.False(t, pending, "a deleted default stays deleted")
		var at string
		require.NoError(t, db.DB.QueryRow(`SELECT offered_at FROM profile_default_seed WHERE alias = 'a'`).Scan(&at))
		assert.Equal(t, offeredAt, at)
	})

	t.Run("existing profile is recorded with source '' and left unchanged", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		require.NoError(t, repo.Create(ctx, provider.Profile{Alias: "a", Kind: provider.ProfileKindChat, Model: "claude-sonnet-5-5"}))
		want, err := repo.Get(ctx, "a")
		require.NoError(t, err)

		enqueued, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{seedFollowingProfile("a", "sonnet")}, nil, nil)
		require.NoError(t, err)
		assert.Empty(t, enqueued)
		source, ok := defaultSeedSource(t, db.DB, "a")
		require.True(t, ok)
		assert.Empty(t, source)
		_, _, pending := pendingPayload(t, db.DB, "a")
		assert.False(t, pending)
		got, err := repo.Get(ctx, "a")
		require.NoError(t, err)
		assert.Equal(t, want, got)
	})

	t.Run("config candidate is recorded and enqueued instead of the bundled one", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		bundled := seedFollowingProfile("a", "sonnet")
		config := pinnedProfile("a", "claude-sonnet-5-5")

		enqueued, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{bundled}, []provider.Profile{config}, nil)
		require.NoError(t, err)
		assert.Equal(t, []string{"a"}, enqueued)
		source, ok := defaultSeedSource(t, db.DB, "a")
		require.True(t, ok)
		assert.Equal(t, "config", source)
		body, _, ok := pendingPayload(t, db.DB, "a")
		require.True(t, ok)
		assert.JSONEq(t, mustJSON(t, config), body)
		assert.NotEqual(t, mustJSON(t, bundled), body)
	})

	t.Run("already pending alias stays pending once with source ''", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		existing := pinnedProfile("a", "existing-model")
		insertPendingSeed(t, db.DB, existing, 4)

		enqueued, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{seedFollowingProfile("a", "sonnet")}, nil, nil)
		require.NoError(t, err)
		assert.Empty(t, enqueued)
		assert.Equal(t, 1, pendingCount(t, db.DB))
		body, position, ok := pendingPayload(t, db.DB, "a")
		require.True(t, ok)
		assert.Equal(t, 4, position)
		assert.JSONEq(t, mustJSON(t, existing), body)
		source, ok := defaultSeedSource(t, db.DB, "a")
		require.True(t, ok)
		assert.Empty(t, source)
	})

	t.Run("never creates the seed state marker", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{seedFollowingProfile("a", "sonnet")}, nil, nil)
		require.NoError(t, err)
		assert.Zero(t, markerCount(t, db.DB))
	})

	t.Run("config_json follows this boot's config", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		bundled := seedFollowingProfile("a", "sonnet")
		config := pinnedProfile("a", "claude-sonnet-5-5")

		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{bundled}, []provider.Profile{config}, nil)
		require.NoError(t, err)
		got, ok := defaultSeedConfigJSON(t, db.DB, "a")
		require.True(t, ok)
		assert.JSONEq(t, mustJSON(t, config), got)

		_, err = repo.EnqueueDefaultSeeds(ctx, []provider.Profile{bundled}, nil, nil)
		require.NoError(t, err)
		got, ok = defaultSeedConfigJSON(t, db.DB, "a")
		require.True(t, ok)
		assert.Empty(t, got, "a later boot without the alias resets config_json to NULL")
	})
}

func TestEnqueueDefaultSeedsConfigReplacesPendingBundled(t *testing.T) {
	ctx := context.Background()
	bundled := seedFollowingProfile("rescue", "opus")
	config := pinnedProfile("rescue", "claude-sonnet-5-5")
	otherConfig := pinnedProfile("rescue", "claude-opus-5-5")

	t.Run("pending bundled row is rewritten to the config candidate", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{bundled}, nil, nil)
		require.NoError(t, err)
		_, position, ok := pendingPayload(t, db.DB, "rescue")
		require.True(t, ok)

		enqueued, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{bundled}, []provider.Profile{config}, nil)
		require.NoError(t, err)
		assert.Equal(t, []string{"rescue"}, enqueued)
		body, gotPosition, ok := pendingPayload(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, position, gotPosition, "the pending row keeps its position")
		assert.JSONEq(t, mustJSON(t, config), body)
		source, ok := defaultSeedSource(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, "config", source)
	})

	t.Run("pending config row is not rewritten by a different config candidate", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{bundled}, []provider.Profile{config}, nil)
		require.NoError(t, err)

		enqueued, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{bundled}, []provider.Profile{otherConfig}, nil)
		require.NoError(t, err)
		assert.Empty(t, enqueued)
		body, _, ok := pendingPayload(t, db.DB, "rescue")
		require.True(t, ok)
		assert.JSONEq(t, mustJSON(t, config), body)
		source, ok := defaultSeedSource(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, "config", source)
	})

	t.Run("pending legacy snapshot that is not stock is not rewritten", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		legacy := pinnedProfile("rescue", "my-own-config-choice")
		recordDefaultSeed(t, db.DB, "rescue", "")
		insertPendingSeed(t, db.DB, legacy, 0)
		stock := seedFollowingProfile("rescue", "opus")

		enqueued, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{bundled}, []provider.Profile{config}, []provider.Profile{stock})
		require.NoError(t, err)
		assert.Empty(t, enqueued)
		body, _, ok := pendingPayload(t, db.DB, "rescue")
		require.True(t, ok)
		assert.JSONEq(t, mustJSON(t, legacy), body)
		source, ok := defaultSeedSource(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Empty(t, source)
	})

	t.Run("nothing is inserted when the bundled row is no longer pending", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{bundled}, nil, nil)
		require.NoError(t, err)
		require.NoError(t, repo.CompleteProfileSeed(ctx, "rescue"))

		enqueued, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{bundled}, []provider.Profile{config}, nil)
		require.NoError(t, err)
		assert.Empty(t, enqueued)
		_, _, pending := pendingPayload(t, db.DB, "rescue")
		assert.False(t, pending)
		source, ok := defaultSeedSource(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, "bundled", source)
	})
}

func TestEnqueueDefaultSeedsLegacyStockRow(t *testing.T) {
	ctx := context.Background()
	stock := provider.Profile{
		Alias:         "coder",
		Kind:          provider.ProfileKindAgent,
		Backend:       "claude-code",
		SelectionMode: provider.SelectionFollowing,
		FollowTarget:  &provider.FollowTarget{Provider: "anthropic", Tier: "opus"},
		AllowedTools:  []string{"Read", "Write", "Edit", "Grep", "Glob", "Bash"},
	}
	var bundled provider.Profile
	for _, p := range provider.BundledDefaults() {
		if p.Alias == "coder" {
			bundled = p
		}
	}
	require.Equal(t, "coder", bundled.Alias)
	config := pinnedProfile("coder", "claude-sonnet-5-5")

	setup := func(t *testing.T) (*ProfileRepo, testDB) {
		db := setupTestDB(t)
		recordDefaultSeed(t, db.DB, "coder", "")
		insertPendingSeed(t, db.DB, stock, 3)
		return NewProfileRepo(db.DB), db
	}

	t.Run("stock row becomes the config candidate", func(t *testing.T) {
		repo, db := setup(t)
		enqueued, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{bundled}, []provider.Profile{config}, []provider.Profile{stock})
		require.NoError(t, err)
		assert.Contains(t, enqueued, "coder")
		body, position, ok := pendingPayload(t, db.DB, "coder")
		require.True(t, ok)
		assert.Equal(t, 3, position)
		assert.JSONEq(t, mustJSON(t, config), body)
		source, ok := defaultSeedSource(t, db.DB, "coder")
		require.True(t, ok)
		assert.Equal(t, "config", source)
	})

	t.Run("stock row becomes the current bundled candidate without config", func(t *testing.T) {
		repo, db := setup(t)
		enqueued, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{bundled}, nil, []provider.Profile{stock})
		require.NoError(t, err)
		assert.Contains(t, enqueued, "coder")
		body, position, ok := pendingPayload(t, db.DB, "coder")
		require.True(t, ok)
		assert.Equal(t, 3, position)
		assert.JSONEq(t, mustJSON(t, bundled), body)
		source, ok := defaultSeedSource(t, db.DB, "coder")
		require.True(t, ok)
		assert.Equal(t, "bundled", source)
		assert.Equal(t, "anthropic", bundled.FollowTarget.Provider)
		assert.Equal(t, "sonnet", bundled.FollowTarget.Tier)
	})

	t.Run("a non-stock legacy snapshot is left alone", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		legacy := pinnedProfile("coder", "my-own-config-choice")
		recordDefaultSeed(t, db.DB, "coder", "")
		insertPendingSeed(t, db.DB, legacy, 1)

		enqueued, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{bundled}, []provider.Profile{config}, []provider.Profile{stock})
		require.NoError(t, err)
		assert.Empty(t, enqueued)
		body, _, ok := pendingPayload(t, db.DB, "coder")
		require.True(t, ok)
		assert.JSONEq(t, mustJSON(t, legacy), body)
		source, ok := defaultSeedSource(t, db.DB, "coder")
		require.True(t, ok)
		assert.Empty(t, source)
	})

	t.Run("a stored coder profile leaves everything alone", func(t *testing.T) {
		repo, db := setup(t)
		require.NoError(t, repo.Create(ctx, provider.Profile{Alias: "coder", Kind: provider.ProfileKindAgent, Backend: "claude-code", Model: "stored-model"}))
		before := readSeedRowState(t, db.DB, "coder")

		enqueued, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{bundled}, []provider.Profile{config}, []provider.Profile{stock})
		require.NoError(t, err)
		assert.Empty(t, enqueued)
		after := readSeedRowState(t, db.DB, "coder")
		assert.Equal(t, before.Source, after.Source)
		assert.Equal(t, before.HasPending, after.HasPending)
		assert.Equal(t, before.Position, after.Position)
		assert.Equal(t, before.ProfileJSON, after.ProfileJSON)
	})
}

func TestDefaultSeedWritesAreAtomic(t *testing.T) {
	ctx := context.Background()
	bundled := seedFollowingProfile("rescue", "opus")
	config := pinnedProfile("rescue", "claude-sonnet-5-5")
	coderStock := provider.Profile{
		Alias:         "coder",
		Kind:          provider.ProfileKindAgent,
		Backend:       "claude-code",
		SelectionMode: provider.SelectionFollowing,
		FollowTarget:  &provider.FollowTarget{Provider: "anthropic", Tier: "opus"},
		AllowedTools:  []string{"Read", "Write", "Edit", "Grep", "Glob", "Bash"},
	}
	var coderBundled provider.Profile
	for _, p := range provider.BundledDefaults() {
		if p.Alias == "coder" {
			coderBundled = p
		}
	}
	coderConfig := pinnedProfile("coder", "claude-sonnet-5-5")

	trigger := func(t *testing.T, db *sql.DB, ddl string) {
		t.Helper()
		_, err := db.Exec(ddl)
		require.NoError(t, err)
	}
	dropTrigger := func(t *testing.T, db *sql.DB) {
		t.Helper()
		_, err := db.Exec(`DROP TRIGGER f`)
		require.NoError(t, err)
	}

	t.Run("first offer: fault the default-seed insert", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		trigger(t, db.DB, `CREATE TRIGGER f BEFORE INSERT ON profile_default_seed WHEN NEW.alias = 'a' BEGIN SELECT RAISE(ABORT, 'injected'); END;`)
		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{seedFollowingProfile("a", "sonnet")}, nil, nil)
		require.Error(t, err)
		assert.Equal(t, seedRowState{}, readSeedRowState(t, db.DB, "a"))
		dropTrigger(t, db.DB)
		_, err = repo.EnqueueDefaultSeeds(ctx, []provider.Profile{seedFollowingProfile("a", "sonnet")}, nil, nil)
		require.NoError(t, err)
		source, ok := defaultSeedSource(t, db.DB, "a")
		require.True(t, ok)
		assert.Equal(t, "bundled", source)
	})

	t.Run("first offer: fault the pending insert", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		trigger(t, db.DB, `CREATE TRIGGER f BEFORE INSERT ON profile_seed_pending WHEN NEW.alias = 'a' BEGIN SELECT RAISE(ABORT, 'injected'); END;`)
		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{seedFollowingProfile("a", "sonnet")}, nil, nil)
		require.Error(t, err)
		assert.Equal(t, seedRowState{}, readSeedRowState(t, db.DB, "a"))
		dropTrigger(t, db.DB)
		_, err = repo.EnqueueDefaultSeeds(ctx, []provider.Profile{seedFollowingProfile("a", "sonnet")}, nil, nil)
		require.NoError(t, err)
		source, ok := defaultSeedSource(t, db.DB, "a")
		require.True(t, ok)
		assert.Equal(t, "bundled", source)
	})

	t.Run("ReplaceProfileSeed: fault the pending update", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		invalid := pinnedProfile("rescue", "")
		recordDefaultSeed(t, db.DB, "rescue", "")
		insertPendingSeed(t, db.DB, invalid, 2)
		before := readSeedRowState(t, db.DB, "rescue")
		trigger(t, db.DB, `CREATE TRIGGER f BEFORE UPDATE ON profile_seed_pending WHEN NEW.alias = 'rescue' BEGIN SELECT RAISE(ABORT, 'injected'); END;`)
		require.Error(t, repo.ReplaceProfileSeed(ctx, bundled))
		assert.Equal(t, before, readSeedRowState(t, db.DB, "rescue"))
	})

	t.Run("ReplaceProfileSeed: fault the source update", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		invalid := pinnedProfile("rescue", "")
		recordDefaultSeed(t, db.DB, "rescue", "")
		insertPendingSeed(t, db.DB, invalid, 2)
		before := readSeedRowState(t, db.DB, "rescue")
		trigger(t, db.DB, `CREATE TRIGGER f BEFORE UPDATE OF source ON profile_default_seed WHEN NEW.alias = 'rescue' AND OLD.source = '' AND NEW.source = 'bundled' BEGIN SELECT RAISE(ABORT, 'injected'); END;`)
		require.Error(t, repo.ReplaceProfileSeed(ctx, bundled))
		assert.Equal(t, before, readSeedRowState(t, db.DB, "rescue"))
	})

	t.Run("config replaces pending bundled: fault the pending update", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{bundled}, nil, nil)
		require.NoError(t, err)
		before := readSeedRowState(t, db.DB, "rescue")
		trigger(t, db.DB, `CREATE TRIGGER f BEFORE UPDATE ON profile_seed_pending WHEN NEW.alias = 'rescue' BEGIN SELECT RAISE(ABORT, 'injected'); END;`)
		_, err = repo.EnqueueDefaultSeeds(ctx, []provider.Profile{bundled}, []provider.Profile{config}, nil)
		require.Error(t, err)
		assert.Equal(t, before, readSeedRowState(t, db.DB, "rescue"))
	})

	t.Run("config replaces pending bundled: fault the source update", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{bundled}, nil, nil)
		require.NoError(t, err)
		before := readSeedRowState(t, db.DB, "rescue")
		trigger(t, db.DB, `CREATE TRIGGER f BEFORE UPDATE OF source ON profile_default_seed WHEN NEW.alias = 'rescue' AND OLD.source = 'bundled' AND NEW.source = 'config' BEGIN SELECT RAISE(ABORT, 'injected'); END;`)
		_, err = repo.EnqueueDefaultSeeds(ctx, []provider.Profile{bundled}, []provider.Profile{config}, nil)
		require.Error(t, err)
		assert.Equal(t, before, readSeedRowState(t, db.DB, "rescue"))
	})

	legacySetup := func(t *testing.T) (*ProfileRepo, testDB) {
		db := setupTestDB(t)
		recordDefaultSeed(t, db.DB, "coder", "")
		insertPendingSeed(t, db.DB, coderStock, 5)
		return NewProfileRepo(db.DB), db
	}
	for _, tc := range []struct {
		name       string
		config     []provider.Profile
		to         string
		wantConfig bool
	}{
		{name: "bundled", config: nil, to: "bundled"},
		{name: "config", config: []provider.Profile{coderConfig}, to: "config", wantConfig: true},
	} {
		tc := tc
		t.Run("legacy stock to "+tc.name+": fault the pending update", func(t *testing.T) {
			repo, db := legacySetup(t)
			before := readSeedRowState(t, db.DB, "coder")
			trigger(t, db.DB, `CREATE TRIGGER f BEFORE UPDATE ON profile_seed_pending WHEN NEW.alias = 'coder' BEGIN SELECT RAISE(ABORT, 'injected'); END;`)
			_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{coderBundled}, tc.config, []provider.Profile{coderStock})
			require.Error(t, err)
			assert.Equal(t, before, readSeedRowState(t, db.DB, "coder"))
		})
		t.Run("legacy stock to "+tc.name+": fault the source update", func(t *testing.T) {
			repo, db := legacySetup(t)
			before := readSeedRowState(t, db.DB, "coder")
			trigger(t, db.DB, fmt.Sprintf(`CREATE TRIGGER f BEFORE UPDATE OF source ON profile_default_seed WHEN NEW.alias = 'coder' AND OLD.source = '' AND NEW.source = '%s' BEGIN SELECT RAISE(ABORT, 'injected'); END;`, tc.to))
			_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{coderBundled}, tc.config, []provider.Profile{coderStock})
			require.Error(t, err)
			assert.Equal(t, before, readSeedRowState(t, db.DB, "coder"))
		})
	}
}

func TestFrozenPendingSeeds(t *testing.T) {
	ctx := context.Background()

	setup := func(t *testing.T, source string, pending provider.Profile, record bool) (*ProfileRepo, testDB) {
		db := setupTestDB(t)
		if record {
			recordDefaultSeed(t, db.DB, pending.Alias, source)
		}
		insertPendingSeed(t, db.DB, pending, 0)
		return NewProfileRepo(db.DB), db
	}

	t.Run("following config original is frozen", func(t *testing.T) {
		repo, _ := setup(t, "config", seedFollowingProfile("a", "sonnet"), true)
		got, err := repo.FrozenPendingSeeds(ctx)
		require.NoError(t, err)
		assert.Equal(t, []string{"a"}, got)
	})

	t.Run("following legacy original is frozen", func(t *testing.T) {
		repo, _ := setup(t, "", seedFollowingProfile("a", "sonnet"), true)
		got, err := repo.FrozenPendingSeeds(ctx)
		require.NoError(t, err)
		assert.Equal(t, []string{"a"}, got)
	})

	t.Run("bundled original is not frozen", func(t *testing.T) {
		repo, _ := setup(t, "bundled", seedFollowingProfile("a", "sonnet"), true)
		got, err := repo.FrozenPendingSeeds(ctx)
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("config-only alias is not frozen", func(t *testing.T) {
		repo, _ := setup(t, "", seedFollowingProfile("a", "sonnet"), false)
		got, err := repo.FrozenPendingSeeds(ctx)
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	for _, model := range []string{"", "sonnet", "claude-sonnet-4-5-20250929"} {
		model := model
		t.Run("pinned config original "+model+" is not frozen", func(t *testing.T) {
			repo, _ := setup(t, "config", pinnedProfile("a", model), true)
			got, err := repo.FrozenPendingSeeds(ctx)
			require.NoError(t, err)
			assert.Empty(t, got)
		})
	}

	t.Run("pinned original with a follow target is not frozen", func(t *testing.T) {
		p := pinnedProfile("a", "sonnet")
		p.FollowTarget = &provider.FollowTarget{Provider: "anthropic", Tier: "sonnet"}
		repo, _ := setup(t, "config", p, true)
		got, err := repo.FrozenPendingSeeds(ctx)
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("following original with no follow target is not frozen", func(t *testing.T) {
		p := seedFollowingProfile("a", "sonnet")
		p.FollowTarget = nil
		repo, _ := setup(t, "config", p, true)
		got, err := repo.FrozenPendingSeeds(ctx)
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("alias with no pending row is not frozen", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		recordDefaultSeed(t, db.DB, "a", "config")
		got, err := repo.FrozenPendingSeeds(ctx)
		require.NoError(t, err)
		assert.Empty(t, got)
		require.NoError(t, repo.Create(ctx, provider.Profile{Alias: "a", Kind: provider.ProfileKindChat, Model: "claude-sonnet-5-5"}))
		got, err = repo.FrozenPendingSeeds(ctx)
		require.NoError(t, err)
		assert.Empty(t, got)
	})
}

func TestEnqueueDefaultSeedsFirstConfigCandidateWins(t *testing.T) {
	ctx := context.Background()
	x := pinnedProfile("a", "x")
	y := pinnedProfile("a", "y")
	bundled := seedFollowingProfile("a", "sonnet")

	t.Run("first offer uses the first config candidate", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{bundled}, []provider.Profile{x, y}, nil)
		require.NoError(t, err)
		body, _, ok := pendingPayload(t, db.DB, "a")
		require.True(t, ok)
		assert.JSONEq(t, mustJSON(t, x), body)
	})

	t.Run("a pending bundled row is replaced by the first config candidate", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{bundled}, nil, nil)
		require.NoError(t, err)
		_, err = repo.EnqueueDefaultSeeds(ctx, []provider.Profile{bundled}, []provider.Profile{x, y}, nil)
		require.NoError(t, err)
		body, _, ok := pendingPayload(t, db.DB, "a")
		require.True(t, ok)
		assert.JSONEq(t, mustJSON(t, x), body)
	})
}

func TestReplaceProfileSeedRecordsSource(t *testing.T) {
	ctx := context.Background()
	var bundled provider.Profile
	for _, p := range provider.BundledDefaults() {
		if p.Alias == "rescue" {
			bundled = p
		}
	}
	require.NotEmpty(t, bundled.Alias)
	config := pinnedProfile("rescue", "claude-sonnet-5-5")
	otherConfig := pinnedProfile("rescue", "claude-opus-5-5")
	invalid := provider.Profile{Alias: "rescue", Kind: provider.ProfileKindAgent, SelectionMode: provider.SelectionPinned}

	t.Run("no config candidate records bundled, then a later config boot replaces it", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{bundled}, nil, nil)
		require.NoError(t, err)
		require.NoError(t, repo.ReplaceProfileSeed(ctx, invalid))
		configJSON, ok := defaultSeedConfigJSON(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Empty(t, configJSON)

		require.NoError(t, repo.ReplaceProfileSeed(ctx, bundled))
		source, ok := defaultSeedSource(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, "bundled", source)
		body, _, ok := pendingPayload(t, db.DB, "rescue")
		require.True(t, ok)
		assert.JSONEq(t, mustJSON(t, bundled), body)

		_, err = repo.EnqueueDefaultSeeds(ctx, []provider.Profile{bundled}, []provider.Profile{config}, nil)
		require.NoError(t, err)
		source, ok = defaultSeedSource(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, "config", source)
		body, _, ok = pendingPayload(t, db.DB, "rescue")
		require.True(t, ok)
		assert.JSONEq(t, mustJSON(t, config), body)
	})

	t.Run("an identical config candidate records config and protects the row", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{bundled}, []provider.Profile{bundled}, nil)
		require.NoError(t, err)
		require.NoError(t, repo.ReplaceProfileSeed(ctx, invalid))

		require.NoError(t, repo.ReplaceProfileSeed(ctx, bundled))
		source, ok := defaultSeedSource(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, "config", source)

		_, err = repo.EnqueueDefaultSeeds(ctx, []provider.Profile{bundled}, []provider.Profile{otherConfig}, nil)
		require.NoError(t, err)
		source, ok = defaultSeedSource(t, db.DB, "rescue")
		require.True(t, ok)
		assert.Equal(t, "config", source)
		body, _, ok := pendingPayload(t, db.DB, "rescue")
		require.True(t, ok)
		assert.JSONEq(t, mustJSON(t, bundled), body, "a config-owned original is not replaced by this step")
	})

	t.Run("an alias without a record is rewritten and gets no record", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		insertPendingSeed(t, db.DB, invalid, 0)
		require.NoError(t, repo.ReplaceProfileSeed(ctx, bundled))
		body, _, ok := pendingPayload(t, db.DB, "rescue")
		require.True(t, ok)
		assert.JSONEq(t, mustJSON(t, bundled), body)
		source, ok := defaultSeedSource(t, db.DB, "rescue")
		assert.False(t, ok)
		assert.Empty(t, source)
	})
}

func TestPendingProfileSeedSkipsRecordedAliases(t *testing.T) {
	ctx := context.Background()

	t.Run("recorded aliases are filtered before the snapshot", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		recordDefaultSeed(t, db.DB, "a", "")
		a, b := pinnedProfile("a", "a-model"), pinnedProfile("b", "b-model")

		pending, err := repo.PendingProfileSeed(ctx, []provider.Profile{a, b})
		require.NoError(t, err)
		require.Len(t, pending, 1)
		assert.Equal(t, "b", pending[0].Alias)
		assert.Equal(t, 1, markerCount(t, db.DB))
		_, _, hasA := pendingPayload(t, db.DB, "a")
		assert.False(t, hasA)
	})

	t.Run("a marker already set adds nothing", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		_, err := repo.PendingProfileSeed(ctx, []provider.Profile{pinnedProfile("a", "a-model")})
		require.NoError(t, err)
		_, err = repo.PendingProfileSeed(ctx, []provider.Profile{pinnedProfile("c", "c-model")})
		require.NoError(t, err)
		_, _, hasC := pendingPayload(t, db.DB, "c")
		assert.False(t, hasC)
	})

	t.Run("only recorded candidates leave the snapshot open", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		recordDefaultSeed(t, db.DB, "a", "")
		a, c := pinnedProfile("a", "a-model"), pinnedProfile("c", "c-model")

		pending, err := repo.PendingProfileSeed(ctx, []provider.Profile{a})
		require.NoError(t, err)
		assert.Empty(t, pending)
		assert.Zero(t, markerCount(t, db.DB), "no unrecorded candidate means no snapshot")

		pending, err = repo.PendingProfileSeed(ctx, []provider.Profile{a, c})
		require.NoError(t, err)
		require.Len(t, pending, 1)
		assert.Equal(t, "c", pending[0].Alias)
		assert.Equal(t, 1, markerCount(t, db.DB))
	})

	t.Run("stored-profile guard still writes the marker", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		recordDefaultSeed(t, db.DB, "a", "")
		require.NoError(t, repo.Create(ctx, provider.Profile{Alias: "stored", Kind: provider.ProfileKindChat, Model: "claude-sonnet-5-5"}))

		_, err := repo.PendingProfileSeed(ctx, []provider.Profile{pinnedProfile("a", "a-model")})
		require.NoError(t, err)
		assert.Equal(t, 1, markerCount(t, db.DB))
	})

	t.Run("mixed queue keeps bundled rows first after reopen", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "seeds.db")
		db, err := Open(path)
		require.NoError(t, err)
		require.NoError(t, RunMigrations(db))
		repo := NewProfileRepo(db)
		x, y := seedFollowingProfile("x", "sonnet"), seedFollowingProfile("y", "opus")
		c, d := pinnedProfile("c", "c-model"), pinnedProfile("d", "d-model")
		_, err = repo.EnqueueDefaultSeeds(ctx, []provider.Profile{x, y}, nil, nil)
		require.NoError(t, err)
		_, err = repo.PendingProfileSeed(ctx, []provider.Profile{x, y, c, d})
		require.NoError(t, err)
		positions := map[string]int{}
		for _, alias := range []string{"x", "y", "c", "d"} {
			_, position, ok := pendingPayload(t, db, alias)
			require.True(t, ok)
			positions[alias] = position
		}
		assert.Less(t, positions["y"], positions["c"])
		assert.Less(t, positions["c"], positions["d"])
		assert.Len(t, map[int]bool{positions["x"]: true, positions["y"]: true, positions["c"]: true, positions["d"]: true}, 4, "positions are distinct")
		require.NoError(t, db.Close())

		db, err = Open(path)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })
		repo = NewProfileRepo(db)
		pending, err := repo.PendingProfileSeed(ctx, nil)
		require.NoError(t, err)
		var aliases []string
		for _, p := range pending {
			aliases = append(aliases, p.Alias)
		}
		assert.Equal(t, []string{"x", "y", "c", "d"}, aliases)
	})
}

func TestDeleteClearsPendingSeed(t *testing.T) {
	ctx := context.Background()

	t.Run("recorded default loses its pending seed on delete", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		_, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{seedFollowingProfile("a", "sonnet")}, nil, nil)
		require.NoError(t, err)
		require.NoError(t, repo.Create(ctx, provider.Profile{Alias: "a", Kind: provider.ProfileKindChat, Model: "claude-sonnet-5-5"}))
		stored, err := repo.Get(ctx, "a")
		require.NoError(t, err)
		require.NoError(t, repo.DeleteExpected(ctx, stored))

		pending, err := repo.PendingProfileSeed(ctx, nil)
		require.NoError(t, err)
		for _, p := range pending {
			assert.NotEqual(t, "a", p.Alias)
		}
		_, _, stillPending := pendingPayload(t, db.DB, "a")
		assert.False(t, stillPending)
	})

	t.Run("config-only alias keeps its pending seed on delete", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewProfileRepo(db.DB)
		insertPendingSeed(t, db.DB, seedFollowingProfile("b", "sonnet"), 0)
		require.NoError(t, repo.Create(ctx, provider.Profile{Alias: "b", Kind: provider.ProfileKindChat, Model: "claude-sonnet-5-5"}))
		stored, err := repo.Get(ctx, "b")
		require.NoError(t, err)
		require.NoError(t, repo.DeleteExpected(ctx, stored))

		_, _, stillPending := pendingPayload(t, db.DB, "b")
		assert.True(t, stillPending)
		pending, err := repo.PendingProfileSeed(ctx, nil)
		require.NoError(t, err)
		require.Len(t, pending, 1)
		assert.Equal(t, "b", pending[0].Alias)
	})
}

func TestMigration042BackfillsLegacyDefaults(t *testing.T) {
	legacy := []string{"default-chat", "default-agent", "assessor", "interviewer", "planner", "reviewer", "coder"}
	oldSchema := func(t *testing.T) *sql.DB {
		t.Helper()
		db, err := Open(":memory:")
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })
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
			_, err := fmt.Sscanf(name, "%d_", &version)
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

	t.Run("marker-gated backfill records only legacy aliases with profiles", func(t *testing.T) {
		db := oldSchema(t)
		_, err := db.Exec(`INSERT INTO profile_seed_state (id) VALUES (1)`)
		require.NoError(t, err)
		repo := NewProfileRepo(db)
		present := []string{"default-chat", "assessor", "coder", "custom"}
		for _, alias := range present {
			require.NoError(t, repo.Create(context.Background(), provider.Profile{Alias: alias, Kind: provider.ProfileKindChat, Model: "stored-" + alias}))
		}
		require.NoError(t, RunMigrations(db))

		rows, err := db.Query(`SELECT alias, source FROM profile_default_seed ORDER BY alias`)
		require.NoError(t, err)
		defer rows.Close()
		got := map[string]string{}
		for rows.Next() {
			var alias, source string
			require.NoError(t, rows.Scan(&alias, &source))
			got[alias] = source
		}
		require.NoError(t, rows.Err())
		assert.Equal(t, map[string]string{
			"default-chat": "",
			"assessor":     "",
			"coder":        "",
		}, got)
		for _, alias := range legacy {
			if alias == "default-chat" || alias == "assessor" || alias == "coder" {
				continue
			}
			_, ok := got[alias]
			assert.False(t, ok, "%s has no profile and must be offered later", alias)
		}
		_, ok := got["rescue"]
		assert.False(t, ok)
		_, ok = got["toil"]
		assert.False(t, ok)
	})

	t.Run("a fresh database without the marker records nothing", func(t *testing.T) {
		db := oldSchema(t)
		repo := NewProfileRepo(db)
		require.NoError(t, repo.Create(context.Background(), provider.Profile{Alias: "coder", Kind: provider.ProfileKindChat, Model: "stored-coder"}))
		require.NoError(t, RunMigrations(db))
		var n int
		require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM profile_default_seed`).Scan(&n))
		assert.Zero(t, n)
	})
}

// ---------------------------------------------------------------------------
// Hardening: edge cases and bad input for the per-alias record.
// ---------------------------------------------------------------------------

// An empty offering is a no-op: it must not create the state marker, a record,
// or a pending row, so a boot with nothing to offer leaves the one-time
// snapshot open.
func TestEnqueueDefaultSeedsEmptyInput(t *testing.T) {
	ctx := context.Background()
	db := setupTestDB(t)
	repo := NewProfileRepo(db.DB)

	enqueued, err := repo.EnqueueDefaultSeeds(ctx, nil, nil, nil)
	require.NoError(t, err)
	assert.Empty(t, enqueued)
	assert.Zero(t, markerCount(t, db.DB))
	assert.Zero(t, pendingCount(t, db.DB))
	var records int
	require.NoError(t, db.DB.QueryRow(`SELECT COUNT(*) FROM profile_default_seed`).Scan(&records))
	assert.Zero(t, records)
}

// A duplicate bundled alias is offered once, from its first candidate: the
// record and the pending journal can hold only one row per alias.
func TestEnqueueDefaultSeedsDuplicateBundledAlias(t *testing.T) {
	ctx := context.Background()
	db := setupTestDB(t)
	repo := NewProfileRepo(db.DB)
	first := pinnedProfile("a", "first-model")
	second := pinnedProfile("a", "second-model")

	enqueued, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{first, second}, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"a"}, enqueued)
	assert.Equal(t, 1, pendingCount(t, db.DB))
	body, _, ok := pendingPayload(t, db.DB, "a")
	require.True(t, ok)
	assert.JSONEq(t, mustJSON(t, first), body)
}

// Only the bundled aliases are recorded by the enqueuer. A config-only alias
// has no record; the ordinary one-time config snapshot owns it, so recording it
// here would make it look offered before its profile was journaled.
func TestEnqueueDefaultSeedsDoesNotRecordConfigOnlyAliases(t *testing.T) {
	ctx := context.Background()
	db := setupTestDB(t)
	repo := NewProfileRepo(db.DB)
	bundled := seedFollowingProfile("a", "sonnet")
	configA := pinnedProfile("a", "config-a")
	configOnly := pinnedProfile("config-only", "config-model")

	enqueued, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{bundled}, []provider.Profile{configA, configOnly}, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"a"}, enqueued)

	source, ok := defaultSeedSource(t, db.DB, "a")
	require.True(t, ok)
	assert.Equal(t, "config", source)
	_, ok = defaultSeedSource(t, db.DB, "config-only")
	assert.False(t, ok, "a config-only alias has no bundled-alias record")
	_, _, pending := pendingPayload(t, db.DB, "config-only")
	assert.False(t, pending, "the enqueuer does not journal a config-only alias")
}

// A corrupt legacy journal row aborts the whole call: the alias offered before
// it must not be left half-recorded. Repairing the row lets the same call
// finish.
func TestEnqueueDefaultSeedsMalformedLegacyJournalRollsBack(t *testing.T) {
	ctx := context.Background()
	stock := provider.Profile{
		Alias:         "coder",
		Kind:          provider.ProfileKindAgent,
		Backend:       "claude-code",
		SelectionMode: provider.SelectionFollowing,
		FollowTarget:  &provider.FollowTarget{Provider: "anthropic", Tier: "opus"},
		AllowedTools:  []string{"Read", "Write", "Edit", "Grep", "Glob", "Bash"},
	}
	var coderBundled provider.Profile
	for _, p := range provider.BundledDefaults() {
		if p.Alias == "coder" {
			coderBundled = p
		}
	}
	require.NotEmpty(t, coderBundled.Alias)

	db := setupTestDB(t)
	repo := NewProfileRepo(db.DB)
	recordDefaultSeed(t, db.DB, "coder", "")
	_, err := db.DB.Exec(`INSERT INTO profile_seed_pending (alias, position, profile_json) VALUES ('coder', 0, '{')`)
	require.NoError(t, err)
	coderBefore := readSeedRowState(t, db.DB, "coder")

	_, err = repo.EnqueueDefaultSeeds(ctx, []provider.Profile{seedFollowingProfile("a", "sonnet"), coderBundled}, nil, []provider.Profile{stock})
	require.Error(t, err, "a corrupt pending original is a real error, not a silent skip")
	assert.Contains(t, err.Error(), "coder")
	assert.Equal(t, seedRowState{}, readSeedRowState(t, db.DB, "a"), "the earlier offer is rolled back")
	assert.Equal(t, coderBefore, readSeedRowState(t, db.DB, "coder"))

	_, err = db.DB.Exec(`UPDATE profile_seed_pending SET profile_json = ? WHERE alias = 'coder'`, mustJSON(t, stock))
	require.NoError(t, err)
	enqueued, err := repo.EnqueueDefaultSeeds(ctx, []provider.Profile{seedFollowingProfile("a", "sonnet"), coderBundled}, nil, []provider.Profile{stock})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"a", "coder"}, enqueued)
}

// A corrupt pending original that would otherwise be frozen is reported, not
// silently treated as a malformed selection.
func TestFrozenPendingSeedsMalformedOriginal(t *testing.T) {
	ctx := context.Background()
	db := setupTestDB(t)
	repo := NewProfileRepo(db.DB)
	recordDefaultSeed(t, db.DB, "a", "config")
	_, err := db.DB.Exec(`INSERT INTO profile_seed_pending (alias, position, profile_json) VALUES ('a', 0, '{')`)
	require.NoError(t, err)

	got, err := repo.FrozenPendingSeeds(ctx)
	require.Error(t, err, "a corrupt pending original cannot be classified")
	assert.Empty(t, got)
	assert.Contains(t, err.Error(), "reading pending profile seed")
}

// ReplaceProfileSeed only records a source for a row it actually rewrote. A
// completed alias has no pending row, so the call is a no-op and does not
// disturb the alias's record.
func TestReplaceProfileSeedLeavesCompletedAliasRecordAlone(t *testing.T) {
	ctx := context.Background()
	db := setupTestDB(t)
	repo := NewProfileRepo(db.DB)
	recordDefaultSeed(t, db.DB, "a", "bundled")
	before := readSeedRowState(t, db.DB, "a")

	require.NoError(t, repo.ReplaceProfileSeed(ctx, pinnedProfile("a", "claude-sonnet-5-5")))
	assert.Equal(t, before, readSeedRowState(t, db.DB, "a"))
	assert.Equal(t, "bundled", before.Source)
}

// Reading definitions for validation never writes, and a bad or unreachable
// journal is an error rather than an empty list.
func TestReadPendingProfileDefinitionsUnhappyPaths(t *testing.T) {
	ctx := context.Background()
	db := setupTestDB(t).DB
	repo := NewProfileRepo(db)

	got, err := repo.ReadPendingProfileDefinitions(ctx)
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.Zero(t, markerCount(t, db), "a read does not mark the journal seeded")

	_, err = repo.PendingProfileSeed(ctx, []provider.Profile{
		pinnedProfile("done", "claude-sonnet-5-5"), seedFollowingProfile("waiting", "opus"),
	})
	require.NoError(t, err)
	require.NoError(t, repo.CompleteProfileSeed(ctx, "done"))
	got, err = repo.ReadPendingProfileDefinitions(ctx)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "waiting", got[0].Alias)

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = repo.ReadPendingProfileDefinitions(cancelled)
	require.ErrorIs(t, err, context.Canceled)

	_, err = db.Exec(`UPDATE profile_seed_pending SET profile_json = '{'`)
	require.NoError(t, err)
	got, err = repo.ReadPendingProfileDefinitions(ctx)
	require.Error(t, err)
	assert.Nil(t, got)
}
