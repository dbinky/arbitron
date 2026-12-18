package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/arbitron/arbitron/domain/provider"
)

var _ provider.ProfileSeedStore = (*ProfileRepo)(nil)
var _ provider.DefaultSeedEnqueuer = (*ProfileRepo)(nil)

// PendingProfileSeed records the original seed before its first profile write.
// The marker remains after completion so deleting profiles cannot re-seed them.
// No transaction or DB connection is held during service proof/discovery.
//
// An alias already recorded in profile_default_seed (offered through the
// bundled-default enqueuer) is dropped from the candidates BEFORE the marker
// decision — the stored-profile guard runs first, then the filter — so the
// one-time config snapshot never re-offers a recorded bundled alias (offered
// and deleted, or recorded without an insert). The marker is written and the
// snapshot taken only when at least one candidate remains, so a boot whose
// candidates are all recorded aliases leaves the snapshot open for a later
// config-only alias. The snapshot appends after the journal: its rows take
// positions after the highest position already in profile_seed_pending, in
// candidate order, so bundled rows enqueued earlier at this boot never share
// a position with the snapshot.
func (r *ProfileRepo) PendingProfileSeed(ctx context.Context, candidates []provider.Profile) ([]provider.Profile, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	// Also protect rows created after migration but before the first seed call.
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO profile_seed_state (id)
		SELECT 1 WHERE EXISTS (SELECT 1 FROM profiles)`); err != nil {
		return nil, err
	}
	// A recorded alias is offered only through EnqueueDefaultSeeds; the
	// one-time snapshot must not re-offer one (decision 0071).
	remaining := make([]provider.Profile, 0, len(candidates))
	for _, candidate := range candidates {
		var recorded int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM profile_default_seed WHERE alias = ?`, candidate.Alias).Scan(&recorded); err != nil {
			return nil, err
		}
		if recorded == 0 {
			remaining = append(remaining, candidate)
		}
	}
	var initialized int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM profile_seed_state`).Scan(&initialized); err != nil {
		return nil, err
	}
	if initialized == 0 && len(remaining) > 0 {
		if _, err := tx.ExecContext(ctx, `INSERT INTO profile_seed_state (id) VALUES (1)`); err != nil {
			return nil, err
		}
		var maxPosition sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT MAX(position) FROM profile_seed_pending`).Scan(&maxPosition); err != nil {
			return nil, err
		}
		base := -1
		if maxPosition.Valid {
			base = int(maxPosition.Int64)
		}
		for i, p := range remaining {
			body, err := json.Marshal(p)
			if err != nil {
				return nil, err
			}
			// As with the original create loop, the first duplicate alias wins.
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO profile_seed_pending
				(alias, position, profile_json) VALUES (?, ?, ?)`, p.Alias, base+1+i, string(body)); err != nil {
				return nil, err
			}
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT alias, profile_json FROM profile_seed_pending ORDER BY position`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var pending []provider.Profile
	for rows.Next() {
		var alias, body string
		if err := rows.Scan(&alias, &body); err != nil {
			return nil, err
		}
		var p provider.Profile
		if err := json.Unmarshal([]byte(body), &p); err != nil {
			return nil, fmt.Errorf("reading pending profile seed %q: %w", alias, err)
		}
		if p.Alias != alias {
			return nil, fmt.Errorf("pending profile seed alias mismatch for %q", alias)
		}
		pending = append(pending, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return pending, nil
}

func (r *ProfileRepo) CompleteProfileSeed(ctx context.Context, alias string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM profile_seed_pending WHERE alias = ?`, alias)
	return err
}

// ReplaceProfileSeed rewrites an unfinished entry's original snapshot. A missing
// (completed or never-seeded) alias is left alone. When the alias has a
// profile_default_seed row, the same transaction records the replacement's
// actual source: 'config' when its serialized JSON equals the row's config_json
// (the first config candidate of this boot), otherwise 'bundled'. SeedBatch
// calls this under the mutation lease, which is not a database transaction,
// and only then creates the profile, so a repair must never commit the rewrite
// without its source: a candidate repaired from the bundled list carries
// 'bundled', and the next boot whose config defines the alias replaces it.
func (r *ProfileRepo) ReplaceProfileSeed(ctx context.Context, p provider.Profile) error {
	body, err := json.Marshal(p)
	if err != nil {
		return err
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	rewritten, err := tx.ExecContext(ctx, `UPDATE profile_seed_pending SET profile_json = ? WHERE alias = ?`, string(body), p.Alias)
	if err != nil {
		return err
	}
	n, err := rewritten.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		// A missing (completed or never-seeded) alias is left alone: no
		// pending row was rewritten, so its record keeps its source.
		return tx.Commit()
	}
	var configJSON sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT config_json FROM profile_default_seed WHERE alias = ?`, p.Alias).Scan(&configJSON)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		// A config-only alias: rewritten as today, no record row.
	case err != nil:
		return err
	default:
		source := "bundled"
		if configJSON.Valid && configJSON.String == string(body) {
			source = "config"
		}
		if _, err := tx.ExecContext(ctx, `UPDATE profile_default_seed SET source = ? WHERE alias = ?`, source, p.Alias); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// EnqueueDefaultSeeds offers the bundled default profiles once per alias at
// boot, through the pending-seed journal (decisions 0068-0071, 0073, 0129).
// Everything happens in one transaction:
//
//   - every candidate alias with no profile_default_seed row is recorded; a
//     newly recorded alias with neither a stored profile nor a pending seed
//     is enqueued with this boot's first config candidate for the alias when
//     the config defines it (source 'config'), otherwise with the bundled
//     candidate (source 'bundled'); a recorded alias without an insert keeps
//     source ” (its profile exists, or it is already pending);
//   - config_json is refreshed for every recorded alias, new or old, to this
//     boot's first config candidate for it, or NULL when the config does not
//     define it;
//   - decision 0129: a pending row recorded with source ” whose profile
//     equals the legacy stock default for its alias, for an alias with no
//     stored profile, is re-pointed (position kept) to the config candidate
//     ('config') or, when the config does not define the alias, to the
//     bundled candidate ('bundled');
//   - a still-pending candidate recorded as 'bundled' whose alias this boot's
//     config defines, with no stored profile, is replaced with the config
//     candidate ('config'): a config.yaml alias wins over a bundled default
//     that is still pending.
//
// It returns the aliases it enqueued, then the ones whose pending bundled
// candidate it replaced. It never touches profile_seed_state.
func (r *ProfileRepo) EnqueueDefaultSeeds(ctx context.Context, candidates []provider.Profile, configCandidates []provider.Profile, legacyStock []provider.Profile) ([]string, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	// First occurrence wins for every repeated alias, as in the journal.
	firstByAlias := func(list []provider.Profile) map[string]provider.Profile {
		m := make(map[string]provider.Profile, len(list))
		for _, p := range list {
			if _, ok := m[p.Alias]; !ok {
				m[p.Alias] = p
			}
		}
		return m
	}
	configByAlias := firstByAlias(configCandidates)
	stockByAlias := firstByAlias(legacyStock)
	bundledByAlias := firstByAlias(candidates)

	// recorded tracks the source of every profile_default_seed row, including
	// the ones this call inserts, so later steps in the same transaction see a
	// consistent view.
	recorded := make(map[string]string)
	rows, err := tx.QueryContext(ctx, `SELECT alias, source FROM profile_default_seed`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var alias, source string
		if err := rows.Scan(&alias, &source); err != nil {
			rows.Close()
			return nil, err
		}
		recorded[alias] = source
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	profileExists := func(alias string) (bool, error) {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM profiles WHERE alias = ?`, alias).Scan(&n); err != nil {
			return false, err
		}
		return n > 0, nil
	}
	pendingJSON := func(alias string) (string, bool, error) {
		var body string
		err := tx.QueryRowContext(ctx, `SELECT profile_json FROM profile_seed_pending WHERE alias = ?`, alias).Scan(&body)
		if errors.Is(err, sql.ErrNoRows) {
			return "", false, nil
		}
		if err != nil {
			return "", false, err
		}
		return body, true, nil
	}
	// The position is kept on every rewrite: the row keeps its place in the
	// journal. The config_json refresh and the source transitions are separate
	// statements, so a source change is always its own write.
	rewritePending := func(alias string, p provider.Profile) error {
		body, err := json.Marshal(p)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE profile_seed_pending SET profile_json = ? WHERE alias = ?`, string(body), alias)
		return err
	}
	setSource := func(alias, source string) error {
		_, err := tx.ExecContext(ctx, `UPDATE profile_default_seed SET source = ? WHERE alias = ?`, source, alias)
		return err
	}

	var maxPosition sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT MAX(position) FROM profile_seed_pending`).Scan(&maxPosition); err != nil {
		return nil, err
	}
	position := -1
	if maxPosition.Valid {
		position = int(maxPosition.Int64)
	}

	// Record new aliases and enqueue one candidate per offerable alias, after
	// any existing row, in candidate order.
	var enqueued []string
	now := time.Now().UTC().Format(time.RFC3339)
	for _, candidate := range candidates {
		if _, ok := recorded[candidate.Alias]; ok {
			continue
		}
		exists, err := profileExists(candidate.Alias)
		if err != nil {
			return nil, err
		}
		_, isPending, err := pendingJSON(candidate.Alias)
		if err != nil {
			return nil, err
		}
		source := ""
		var chosen *provider.Profile
		if !exists && !isPending {
			if cfg, ok := configByAlias[candidate.Alias]; ok {
				cp := cfg
				chosen = &cp
				source = "config"
			} else {
				cp := candidate
				chosen = &cp
				source = "bundled"
			}
		}
		if chosen != nil {
			position++
			body, err := json.Marshal(*chosen)
			if err != nil {
				return nil, err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO profile_seed_pending
				(alias, position, profile_json) VALUES (?, ?, ?)`, candidate.Alias, position, string(body)); err != nil {
				return nil, err
			}
		}
		var configJSON any
		if cfg, ok := configByAlias[candidate.Alias]; ok {
			body, err := json.Marshal(cfg)
			if err != nil {
				return nil, err
			}
			configJSON = string(body)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO profile_default_seed
			(alias, offered_at, source, config_json) VALUES (?, ?, ?, ?)`, candidate.Alias, now, source, configJSON); err != nil {
			return nil, err
		}
		recorded[candidate.Alias] = source
		if chosen != nil {
			enqueued = append(enqueued, candidate.Alias)
		}
	}

	// Refresh config_json for every recorded alias, new or old: this boot's
	// first config candidate for the alias, or NULL when the config does not
	// define it.
	for alias := range recorded {
		var configJSON any
		if cfg, ok := configByAlias[alias]; ok {
			body, err := json.Marshal(cfg)
			if err != nil {
				return nil, err
			}
			configJSON = string(body)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE profile_default_seed SET config_json = ? WHERE alias = ?`, configJSON, alias); err != nil {
			return nil, err
		}
	}

	// Decision 0129: a pending row left by an earlier release whose profile
	// equals the shipped stock default of the release before this one, for an
	// alias with no stored profile, counts as stock: it is re-pointed to the
	// current config candidate, or to the bundled one when the config does
	// not define the alias.
	for alias, source := range recorded {
		if source != "" {
			continue
		}
		stock, ok := stockByAlias[alias]
		if !ok {
			continue
		}
		exists, err := profileExists(alias)
		if err != nil {
			return nil, err
		}
		if exists {
			continue
		}
		body, ok, err := pendingJSON(alias)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		var pending provider.Profile
		if err := json.Unmarshal([]byte(body), &pending); err != nil {
			continue // not comparable, so not stock
		}
		if !reflect.DeepEqual(pending, stock) {
			continue
		}
		if cfg, ok := configByAlias[alias]; ok {
			if err := rewritePending(alias, cfg); err != nil {
				return nil, err
			}
			if err := setSource(alias, "config"); err != nil {
				return nil, err
			}
			recorded[alias] = "config"
		} else if bundled, ok := bundledByAlias[alias]; ok {
			if err := rewritePending(alias, bundled); err != nil {
				return nil, err
			}
			if err := setSource(alias, "bundled"); err != nil {
				return nil, err
			}
			recorded[alias] = "bundled"
		}
	}

	// A config.yaml alias always wins over the bundled default for it,
	// including while the bundled candidate is still pending (for example
	// during a catalog outage): rewrite the pending bundled candidate to the
	// config's. A 'config' or '' row is never rewritten by this step.
	var replaced []string
	for _, cfg := range configCandidates {
		if recorded[cfg.Alias] != "bundled" {
			continue
		}
		exists, err := profileExists(cfg.Alias)
		if err != nil {
			return nil, err
		}
		if exists {
			continue
		}
		_, isPending, err := pendingJSON(cfg.Alias)
		if err != nil {
			return nil, err
		}
		if !isPending {
			continue
		}
		if err := rewritePending(cfg.Alias, cfg); err != nil {
			return nil, err
		}
		if err := setSource(cfg.Alias, "config"); err != nil {
			return nil, err
		}
		recorded[cfg.Alias] = "config"
		replaced = append(replaced, cfg.Alias)
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return append(enqueued, replaced...), nil
}

// FrozenPendingSeeds returns every alias whose pending original is protected
// from its bundled candidate: a well-formed following selection recorded with
// source 'config', or source ” (a legacy config snapshot this boot's
// conversions did not claim). A pinned or malformed original is never
// returned: no outage can block its preparation, so nothing freezes it.
func (r *ProfileRepo) FrozenPendingSeeds(ctx context.Context) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT p.alias, p.profile_json, d.source
		FROM profile_seed_pending p JOIN profile_default_seed d ON d.alias = p.alias
		ORDER BY p.position`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var frozen []string
	for rows.Next() {
		var alias, body, source string
		if err := rows.Scan(&alias, &body, &source); err != nil {
			return nil, err
		}
		if source != "config" && source != "" {
			continue
		}
		var p provider.Profile
		if err := json.Unmarshal([]byte(body), &p); err != nil {
			continue
		}
		if p.SelectionMode != provider.SelectionFollowing {
			continue
		}
		if _, err := provider.NormalizeSelection(p); err != nil {
			continue
		}
		frozen = append(frozen, alias)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return frozen, nil
}
