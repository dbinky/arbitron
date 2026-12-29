package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/notification"
	"github.com/google/uuid"
)

// retentionChunk is how many ids one lookup binds.
const retentionChunk = 500

// WorkspaceRetentionRepo implements instance.WorkspaceRetentionRepository.
type WorkspaceRetentionRepo struct {
	db *sql.DB
}

// NewWorkspaceRetentionRepo creates a WorkspaceRetentionRepo on db.
func NewWorkspaceRetentionRepo(db *sql.DB) *WorkspaceRetentionRepo {
	return &WorkspaceRetentionRepo{db: db}
}

// errTreeNotExpired rolls back a tree expiry that must not happen.
var errTreeNotExpired = errors.New("run tree is not expirable")

// markExpiredSQL carries its predicate in the write, so a run that stopped
// being ended, or changed, is not marked whoever changed it.
const markExpiredSQL = `UPDATE instances SET workspace_expired_at = ?
 WHERE id = ? AND state IN ('completed','failed','cancelled')
   AND workspace_expired_at IS NULL AND updated_at <= ?`

// ExpireRunTree implements instance.WorkspaceExpiryMarker.
func (r *WorkspaceRetentionRepo) ExpireRunTree(ctx context.Context, id uuid.UUID, cutoff, at time.Time, allow func(instance.RunTree) bool) (bool, error) {
	err := r.inTx(ctx, func(tx *sql.Tx) error {
		trees, err := listRunTrees(ctx, tx, []uuid.UUID{id})
		if err != nil {
			return err
		}
		if len(trees) != 1 || !allow(trees[0]) {
			return errTreeNotExpired
		}
		for _, m := range trees[0].Members {
			if m.ExpiredAt != nil {
				continue
			}
			res, err := tx.ExecContext(ctx, markExpiredSQL, timeToString(at), uuidToString(m.ID), timeToString(cutoff))
			if err != nil {
				return err
			}
			wrote, err := changed(res)
			if err != nil {
				return err
			}
			if !wrote {
				return errTreeNotExpired
			}
		}
		return nil
	})
	if errors.Is(err, errTreeNotExpired) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("expiring the run tree of %s: %w", id, err)
	}
	return true, nil
}

func knownRunsSQL(n int) string {
	return `SELECT id FROM instances WHERE id IN (` + placeholderList(n) + `)`
}

func reservedRunsSQL(n int) string {
	return `SELECT child_instance_id FROM group_tasks WHERE child_instance_id IN (` + placeholderList(n) + `)`
}

// KnownWorkspaceIDs implements instance.WorkspaceRetentionRepository.
func (r *WorkspaceRetentionRepo) KnownWorkspaceIDs(ctx context.Context, ids []uuid.UUID) (runs, reserved map[uuid.UUID]bool, err error) {
	runs, reserved = map[uuid.UUID]bool{}, map[uuid.UUID]bool{}
	collect := func(tx *sql.Tx, query string, chunk []string, add func(uuid.UUID)) error {
		return eachRow(ctx, tx, query, chunk, func(rows *sql.Rows) error {
			var raw string
			if err := rows.Scan(&raw); err != nil {
				return err
			}
			id, err := parseUUID(raw)
			if err != nil {
				return err
			}
			add(id)
			return nil
		})
	}
	err = r.inTx(ctx, func(tx *sql.Tx) error {
		for chunk := range slices.Chunk(idStrings(ids), retentionChunk) {
			if err := collect(tx, knownRunsSQL(len(chunk)), chunk, func(id uuid.UUID) { runs[id] = true }); err != nil {
				return err
			}
			if err := collect(tx, reservedRunsSQL(len(chunk)), chunk, func(id uuid.UUID) {
				if !runs[id] {
					reserved[id] = true
				}
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, fmt.Errorf("looking up workspace ids: %w", err)
	}
	return runs, reserved, nil
}

// climbRunsSQL reads n runs and all their ancestors with their parent links.
// UNION keeps the visited set, so a link cycle ends. CROSS JOIN fixes the join
// order, so instances is always reached through an index. A parent without a
// row is simply absent from the result.
func climbRunsSQL(n int) string {
	return `WITH RECURSIVE up(id) AS (
  SELECT id FROM instances WHERE id IN (` + placeholderList(n) + `)
  UNION
  SELECT i.parent_instance_id FROM up CROSS JOIN instances i ON i.id = up.id
   WHERE i.parent_instance_id <> ''
)
SELECT i.id, COALESCE(i.parent_instance_id, '') FROM up CROSS JOIN instances i ON i.id = up.id`
}

// descendRunsSQL reads n roots and all their descendants, each with its root
// and whether it started a group run that is not done.
func descendRunsSQL(n int) string {
	return `WITH RECURSIVE down(root, id) AS (
  SELECT id, id FROM instances WHERE id IN (` + placeholderList(n) + `)
  UNION
  SELECT down.root, c.id FROM down CROSS JOIN instances c ON c.parent_instance_id = down.id
)
SELECT down.root, i.id, COALESCE(i.parent_instance_id, ''), i.workflow_name, i.state,
       i.updated_at, i.workspace_expired_at,
       EXISTS (SELECT 1 FROM group_runs g WHERE g.parent_instance_id = i.id AND g.state <> 'done')
  FROM down CROSS JOIN instances i ON i.id = down.id`
}

// treeRow is one run as descendRunsSQL returns it.
type treeRow struct {
	id, parent, workflow, state, updatedAt string
	expiredAt                              sql.NullString
	groupOpen                              bool
}

// ListRunTrees implements instance.WorkspaceRetentionRepository. It reads in
// one transaction, so a tree is never put together from two moments.
func (r *WorkspaceRetentionRepo) ListRunTrees(ctx context.Context, ids []uuid.UUID) ([]instance.RunTree, error) {
	var trees []instance.RunTree
	err := r.inTx(ctx, func(tx *sql.Tx) (err error) {
		trees, err = listRunTrees(ctx, tx, ids)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("listing run trees: %w", err)
	}
	return trees, nil
}

func listRunTrees(ctx context.Context, tx *sql.Tx, ids []uuid.UUID) ([]instance.RunTree, error) {
	parentOf := map[string]string{} // every run met on the climb; "" for a root
	var roots []string
	unresolved := map[string]bool{}
	rowsOf := map[string][]treeRow{}

	given := idStrings(ids)
	for chunk := range slices.Chunk(given, retentionChunk) {
		if err := eachRow(ctx, tx, climbRunsSQL(len(chunk)), chunk, func(rows *sql.Rows) error {
			var id, parent string
			if err := rows.Scan(&id, &parent); err != nil {
				return err
			}
			parentOf[id] = parent
			return nil
		}); err != nil {
			return nil, err
		}
	}
	seen := map[string]bool{}
	for _, id := range given {
		if _, ok := parentOf[id]; !ok {
			continue
		}
		root, resolved := treeRoot(parentOf, id)
		if !seen[root] {
			seen[root] = true
			roots = append(roots, root)
			unresolved[root] = !resolved
		}
	}
	for chunk := range slices.Chunk(roots, retentionChunk) {
		if err := eachRow(ctx, tx, descendRunsSQL(len(chunk)), chunk, func(rows *sql.Rows) error {
			var root string
			var m treeRow
			if err := rows.Scan(&root, &m.id, &m.parent, &m.workflow, &m.state,
				&m.updatedAt, &m.expiredAt, &m.groupOpen); err != nil {
				return err
			}
			rowsOf[root] = append(rowsOf[root], m)
			return nil
		}); err != nil {
			return nil, err
		}
	}
	trees := make([]instance.RunTree, 0, len(roots))
	for _, root := range roots {
		tree := buildRunTree(root, rowsOf[root])
		tree.Held = tree.Held || unresolved[root]
		trees = append(trees, tree)
	}
	return trees, nil
}

// treeRoot follows parent links up from id. When they end at a missing row the
// root is the highest run that exists; when they form a cycle it is the cycle's
// smallest id, whichever run the climb began at. Neither is resolved.
func treeRoot(parentOf map[string]string, id string) (root string, resolved bool) {
	visited := map[string]bool{}
	for !visited[id] {
		visited[id] = true
		parent := parentOf[id]
		if parent == "" {
			return id, true
		}
		if _, ok := parentOf[parent]; !ok {
			return id, false
		}
		id = parent
	}
	root = id
	for next := parentOf[id]; next != id; next = parentOf[next] {
		root = min(root, next)
	}
	return root, false
}

// buildRunTree orders a tree's rows breadth first from its root. A row that
// cannot be read holds the tree; it does not fail the other trees.
func buildRunTree(root string, rows []treeRow) instance.RunTree {
	var tree instance.RunTree
	byID := make(map[string]treeRow, len(rows))
	children := map[string][]string{}
	for _, row := range rows {
		byID[row.id] = row
		if row.id != root { // in a cycle the root is also a child
			children[row.parent] = append(children[row.parent], row.id)
		}
	}
	for queue := []string{root}; len(queue) > 0; queue = queue[1:] {
		row := byID[queue[0]]
		queue = append(queue, children[row.id]...)
		tree.Held = tree.Held || row.groupOpen

		id, err := parseUUID(row.id)
		if err != nil {
			tree.Held = true
			continue
		}
		member := instance.RunTreeMember{ID: id, WorkflowName: row.workflow, State: instance.State(row.state)}
		var updatedErr, expiredErr error
		member.UpdatedAt, updatedErr = parseTime(row.updatedAt)
		member.ExpiredAt, expiredErr = nullStringToTimePtr(row.expiredAt)
		tree.Held = tree.Held || updatedErr != nil || expiredErr != nil
		tree.Members = append(tree.Members, member)
	}
	return tree
}

// GetExpiryNotice implements instance.WorkspaceRetentionRepository.
func (r *WorkspaceRetentionRepo) GetExpiryNotice(ctx context.Context) (*instance.ExpiryNotice, error) {
	var raw string
	var n instance.ExpiryNotice
	err := r.db.QueryRowContext(ctx, `SELECT noticed_at, retention_days FROM workspace_expiry_notice`).
		Scan(&raw, &n.RetentionDays)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading workspace expiry notice: %w", err)
	}
	if n.NoticedAt, err = parseTime(raw); err != nil {
		return nil, fmt.Errorf("reading workspace expiry notice: %w", err)
	}
	return &n, nil
}

// SaveExpiryNotice implements instance.WorkspaceRetentionRepository. It
// replaces a stored notice.
func (r *WorkspaceRetentionRepo) SaveExpiryNotice(ctx context.Context, n instance.ExpiryNotice, alert *notification.Notification) error {
	if alert == nil {
		return errors.New("saving workspace expiry notice: notification is required")
	}
	err := r.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO workspace_expiry_notice (singleton, noticed_at, retention_days)
 VALUES (1, ?, ?)
 ON CONFLICT (singleton) DO UPDATE SET noticed_at = excluded.noticed_at, retention_days = excluded.retention_days`,
			timeToString(n.NoticedAt), n.RetentionDays); err != nil {
			return err
		}
		return insertNotification(ctx, tx, alert)
	})
	if err != nil {
		return fmt.Errorf("saving workspace expiry notice: %w", err)
	}
	return nil
}

// SetExpiryNoticeDays implements instance.WorkspaceRetentionRepository.
func (r *WorkspaceRetentionRepo) SetExpiryNoticeDays(ctx context.Context, days int) error {
	if days <= 0 {
		return fmt.Errorf("updating workspace expiry notice: days must be positive, got %d", days)
	}
	if _, err := r.db.ExecContext(ctx, `UPDATE workspace_expiry_notice SET retention_days = ?`, days); err != nil {
		return fmt.Errorf("updating workspace expiry notice: %w", err)
	}
	return nil
}

// ClearExpiryNotice implements instance.WorkspaceRetentionRepository.
func (r *WorkspaceRetentionRepo) ClearExpiryNotice(ctx context.Context) error {
	if _, err := r.db.ExecContext(ctx, `DELETE FROM workspace_expiry_notice`); err != nil {
		return fmt.Errorf("clearing workspace expiry notice: %w", err)
	}
	return nil
}

// inTx runs fn in one transaction and commits only if it succeeds. The database
// has a single connection, so fn must use tx for every statement.
func (r *WorkspaceRetentionRepo) inTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after a successful Commit
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// eachRow runs query with ids bound and calls scan for each row. The result set
// is closed when it returns.
func eachRow(ctx context.Context, tx *sql.Tx, query string, ids []string, scan func(*sql.Rows) error) error {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

func idStrings(ids []uuid.UUID) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = uuidToString(id)
	}
	return out
}

func placeholderList(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}
