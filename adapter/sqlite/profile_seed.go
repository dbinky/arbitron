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

// EnqueueDefaultSeeds records every bundled alias that this database has not
// been offered yet and journals its first candidate. In one transaction it:
//
//   - records each unrecorded candidate alias, and unless that alias already
//     has a profile or a pending row, enqueues the first config candidate when
//     the config defines the alias (source 'config') or the bundled candidate
//     (source 'bundled');
//   - keeps every recorded alias's config_json at this boot's first config
//     candidate for it, or NULL when the config does not define it;
//   - converts a legacy stock-equal pending row (source ”) to the first
//     config candidate or, without one, to the current bundled candidate
//     (decision 0129);
//   - replaces a pending bundled row with the first config candidate for its
//     alias (the config is an override layer over the bundled list).
//
// It never touches profile_seed_state. The aliases it enqueued or replaced are
// returned.
func (r *ProfileRepo) EnqueueDefaultSeeds(ctx context.Context, candidates []provider.Profile, configCandidates []provider.Profile, legacyStock []provider.Profile) ([]string, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	firstConfig := make(map[string]provider.Profile, len(configCandidates))
	for _, p := range configCandidates {
		if _, ok := firstConfig[p.Alias]; !ok {
			firstConfig[p.Alias] = p.Clone()
		}
	}
	bundled := make(map[string]provider.Profile, len(candidates))
	for _, p := range candidates {
		if _, ok := bundled[p.Alias]; !ok {
			bundled[p.Alias] = p.Clone()
		}
	}
	stock := make(map[string]provider.Profile, len(legacyStock))
	for _, p := range legacyStock {
		if _, ok := stock[p.Alias]; !ok {
			stock[p.Alias] = p.Clone()
		}
	}

	now := time.Now().UTC().Format(time.RFC3339)
	returned := map[string]bool{}
	var enqueued []string
	mark := func(alias string) {
		if !returned[alias] {
			returned[alias] = true
			enqueued = append(enqueued, alias)
		}
	}

	var nextPosition int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(position), -1) + 1 FROM profile_seed_pending`).Scan(&nextPosition); err != nil {
		return nil, err
	}

	seenCandidate := map[string]bool{}
	for _, p := range candidates {
		alias := p.Alias
		if seenCandidate[alias] {
			continue
		}
		seenCandidate[alias] = true

		var recorded int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM profile_default_seed WHERE alias = ?`, alias).Scan(&recorded); err != nil {
			return nil, err
		}
		if recorded > 0 {
			continue
		}

		var profileExists, pendingExists int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM profiles WHERE alias = ?`, alias).Scan(&profileExists); err != nil {
			return nil, err
		}
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM profile_seed_pending WHERE alias = ?`, alias).Scan(&pendingExists); err != nil {
			return nil, err
		}

		source := ""
		var toEnqueue *provider.Profile
		if profileExists == 0 && pendingExists == 0 {
			candidate := p
			if c, ok := firstConfig[alias]; ok {
				candidate, source = c, "config"
			} else {
				source = "bundled"
			}
			toEnqueue = &candidate
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO profile_default_seed (alias, offered_at, source) VALUES (?, ?, ?)`, alias, now, source); err != nil {
			return nil, err
		}
		if toEnqueue != nil {
			body, err := json.Marshal(*toEnqueue)
			if err != nil {
				return nil, err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO profile_seed_pending (alias, position, profile_json) VALUES (?, ?, ?)`, alias, nextPosition, string(body)); err != nil {
				return nil, err
			}
			nextPosition++
			mark(alias)
		}
	}

	// config_json tracks this boot's first config candidate for every recorded
	// alias, including aliases recorded by an earlier boot.
	rows, err := tx.QueryContext(ctx, `SELECT alias FROM profile_default_seed`)
	if err != nil {
		return nil, err
	}
	var recordedAliases []string
	for rows.Next() {
		var alias string
		if err := rows.Scan(&alias); err != nil {
			rows.Close()
			return nil, err
		}
		recordedAliases = append(recordedAliases, alias)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for _, alias := range recordedAliases {
		if c, ok := firstConfig[alias]; ok {
			body, err := json.Marshal(c)
			if err != nil {
				return nil, err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE profile_default_seed SET config_json = ? WHERE alias = ?`, string(body), alias); err != nil {
				return nil, err
			}
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE profile_default_seed SET config_json = NULL WHERE alias = ?`, alias); err != nil {
			return nil, err
		}
	}

	// Legacy stock-equal pending rows (decision 0129): a row journaled before
	// this release with no known origin, equal to the release-before's stock
	// default, is treated as stock and re-pointed at the config or bundled
	// candidate. A differing legacy row is the user's own config snapshot.
	for _, alias := range recordedAliases {
		var source string
		if err := tx.QueryRowContext(ctx, `SELECT source FROM profile_default_seed WHERE alias = ?`, alias).Scan(&source); err != nil {
			return nil, err
		}
		if source != "" {
			continue
		}
		legacy, ok := stock[alias]
		if !ok {
			continue
		}
		var profileExists int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM profiles WHERE alias = ?`, alias).Scan(&profileExists); err != nil {
			return nil, err
		}
		if profileExists > 0 {
			continue
		}
		var pendingJSON string
		if err := tx.QueryRowContext(ctx, `SELECT profile_json FROM profile_seed_pending WHERE alias = ?`, alias).Scan(&pendingJSON); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return nil, err
		}
		var pending provider.Profile
		if err := json.Unmarshal([]byte(pendingJSON), &pending); err != nil {
			return nil, fmt.Errorf("reading pending profile seed %q: %w", alias, err)
		}
		if !reflect.DeepEqual(pending, legacy) {
			continue
		}
		target, hasBundled := bundled[alias]
		targetSource := "bundled"
		if c, ok := firstConfig[alias]; ok {
			target, targetSource = c, "config"
		} else if !hasBundled {
			continue
		}
		body, err := json.Marshal(target)
		if err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE profile_seed_pending SET profile_json = ? WHERE alias = ?`, string(body), alias); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE profile_default_seed SET source = ? WHERE alias = ?`, targetSource, alias); err != nil {
			return nil, err
		}
		mark(alias)
	}

	// A config profile beats a pending bundled one: the config is an override
	// layer over the bundled list. A pending config or legacy row is never
	// rewritten here.
	seenConfig := map[string]bool{}
	for _, c := range configCandidates {
		alias := c.Alias
		if seenConfig[alias] {
			continue
		}
		seenConfig[alias] = true

		var source string
		if err := tx.QueryRowContext(ctx, `SELECT source FROM profile_default_seed WHERE alias = ?`, alias).Scan(&source); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return nil, err
		}
		if source != "bundled" {
			continue
		}
		var pendingExists int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM profile_seed_pending WHERE alias = ?`, alias).Scan(&pendingExists); err != nil {
			return nil, err
		}
		if pendingExists == 0 {
			continue
		}
		var profileExists int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM profiles WHERE alias = ?`, alias).Scan(&profileExists); err != nil {
			return nil, err
		}
		if profileExists > 0 {
			continue
		}
		body, err := json.Marshal(firstConfig[alias])
		if err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE profile_seed_pending SET profile_json = ? WHERE alias = ?`, string(body), alias); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE profile_default_seed SET source = 'config' WHERE alias = ?`, alias); err != nil {
			return nil, err
		}
		mark(alias)
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return enqueued, nil
}

// PendingProfileSeed records the original seed before its first profile write.
// The marker remains after completion so deleting profiles cannot re-seed them.
// No transaction or DB connection is held during service proof/discovery.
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
	// The per-alias record is authoritative for bundled aliases: the one-time
	// snapshot must not re-insert an alias the record has already settled
	// (offered and deleted, or recorded without an insert).
	filtered := make([]provider.Profile, 0, len(candidates))
	for _, p := range candidates {
		var recorded int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM profile_default_seed WHERE alias = ?`, p.Alias).Scan(&recorded); err != nil {
			return nil, err
		}
		if recorded == 0 {
			filtered = append(filtered, p)
		}
	}
	var initialized int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM profile_seed_state`).Scan(&initialized); err != nil {
		return nil, err
	}
	if initialized == 0 && len(filtered) > 0 {
		if _, err := tx.ExecContext(ctx, `INSERT INTO profile_seed_state (id) VALUES (1)`); err != nil {
			return nil, err
		}
		// Append after the journal: bundled rows enqueued earlier at this boot
		// and config-only snapshot rows never share a position.
		var base int
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(position), -1) + 1 FROM profile_seed_pending`).Scan(&base); err != nil {
			return nil, err
		}
		for i, p := range filtered {
			body, err := json.Marshal(p)
			if err != nil {
				return nil, err
			}
			// As with the original create loop, the first duplicate alias wins.
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO profile_seed_pending
				(alias, position, profile_json) VALUES (?, ?, ?)`, p.Alias, base+i, string(body)); err != nil {
				return nil, err
			}
		}
	}
	pending, err := readPendingSeeds(ctx, tx)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return pending, nil
}

// ReadPendingProfileDefinitions returns the journaled definitions that are not
// yet stored, in journal order, without writing anything. A row is the actual
// pending candidate, config-owned or bundled; an alias that was only offered (a
// per-alias record with no journal row) has no definition here. bundled holds
// the aliases whose pending candidate the per-alias record says came from the
// bundled list.
func (r *ProfileRepo) ReadPendingProfileDefinitions(ctx context.Context) (pending []provider.Profile, bundled map[string]bool, err error) {
	if pending, err = readPendingSeeds(ctx, r.db); err != nil {
		return nil, nil, err
	}
	rows, err := r.db.QueryContext(ctx, `SELECT alias FROM profile_default_seed WHERE source = 'bundled'`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	bundled = map[string]bool{}
	for rows.Next() {
		var alias string
		if err := rows.Scan(&alias); err != nil {
			return nil, nil, err
		}
		bundled[alias] = true
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	return pending, bundled, nil
}

// readPendingSeeds decodes the pending journal in position order.
func readPendingSeeds(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}) ([]provider.Profile, error) {
	rows, err := q.QueryContext(ctx, `SELECT alias, profile_json FROM profile_seed_pending ORDER BY position`)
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
	return pending, rows.Close()
}

// FrozenPendingSeeds returns the aliases whose pending original is a
// well-formed following selection (the only shape an outage can block) and
// whose record is config-owned or a legacy config snapshot. startWork leaves
// their bundled candidate out of the seed list.
func (r *ProfileRepo) FrozenPendingSeeds(ctx context.Context) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT p.alias, p.profile_json
		FROM profile_seed_pending p
		JOIN profile_default_seed d ON d.alias = p.alias
		WHERE d.source IN ('config', '')
		ORDER BY p.position`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var aliases []string
	for rows.Next() {
		var alias, body string
		if err := rows.Scan(&alias, &body); err != nil {
			return nil, err
		}
		var p provider.Profile
		if err := json.Unmarshal([]byte(body), &p); err != nil {
			return nil, fmt.Errorf("reading pending profile seed %q: %w", alias, err)
		}
		normalized, err := provider.NormalizeSelection(p)
		if err != nil || normalized.SelectionMode != provider.SelectionFollowing {
			continue
		}
		aliases = append(aliases, alias)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return aliases, nil
}

func (r *ProfileRepo) CompleteProfileSeed(ctx context.Context, alias string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM profile_seed_pending WHERE alias = ?`, alias)
	return err
}

// ReplaceProfileSeed rewrites an unfinished entry's original snapshot. A missing
// (completed or never-seeded) alias is left alone. In the same transaction it
// records the replacement's source on the alias's per-alias record: 'config'
// when the replacement equals this boot's config_json, otherwise 'bundled'.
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
	result, err := tx.ExecContext(ctx, `UPDATE profile_seed_pending SET profile_json = ? WHERE alias = ?`, string(body), p.Alias)
	if err != nil {
		return err
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if updated > 0 {
		var configJSON sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT config_json FROM profile_default_seed WHERE alias = ?`, p.Alias).Scan(&configJSON)
		switch {
		case err == nil:
			source := "bundled"
			if configJSON.Valid && configJSON.String == string(body) {
				source = "config"
			}
			if _, err := tx.ExecContext(ctx, `UPDATE profile_default_seed SET source = ? WHERE alias = ?`, source, p.Alias); err != nil {
				return err
			}
		case errors.Is(err, sql.ErrNoRows):
			// A config-only alias has no record to update.
		default:
			return err
		}
	}
	return tx.Commit()
}
