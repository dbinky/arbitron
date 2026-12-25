package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/notification"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var _ instance.WorkspaceRetentionRepository = (*WorkspaceRetentionRepo)(nil)

// retentionChanged is when the seeded runs last changed.
var retentionChanged = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

type retentionFixture struct {
	repo  *WorkspaceRetentionRepo
	insts *InstanceRepo
	db    testDB
	ctx   context.Context
}

// newRetentionFixture bounds every call: a query that waits for the single
// connection, or a walk that never ends, fails instead of hanging the package.
func newRetentionFixture(t *testing.T) retentionFixture {
	t.Helper()
	db := setupTestDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return retentionFixture{NewWorkspaceRetentionRepo(db.DB), NewInstanceRepo(db.DB), db, ctx}
}

func (f retentionFixture) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	_, err := f.db.DB.ExecContext(f.ctx, q, args...)
	require.NoError(t, err)
}

// run stores a run below parent (uuid.Nil: a root), last changed at
// retentionChanged.
func (f retentionFixture) run(t *testing.T, parent uuid.UUID, st instance.State) uuid.UUID {
	t.Helper()
	link := instance.SpawnLink{}
	if parent != uuid.Nil {
		link = instance.SpawnLink{ParentInstanceID: parent, ParentNodeID: "n", Mode: instance.SpawnModeFireAndForget}
	}
	inst := newLinkedInstance(link)
	inst.State = st
	require.NoError(t, f.insts.Create(f.ctx, inst))
	f.backdate(t, inst.ID)
	return inst.ID
}

func (f retentionFixture) backdate(t *testing.T, id uuid.UUID) {
	t.Helper()
	f.exec(t, `UPDATE instances SET updated_at = ? WHERE id = ?`, timeToString(retentionChanged), id.String())
}

// stored returns the raw mark and updated_at.
func (f retentionFixture) stored(t *testing.T, id uuid.UUID) (mark sql.NullString, updated string) {
	t.Helper()
	require.NoError(t, f.db.DB.QueryRowContext(f.ctx,
		`SELECT workspace_expired_at, updated_at FROM instances WHERE id = ?`, id.String()).Scan(&mark, &updated))
	return mark, updated
}

func (f retentionFixture) trees(t *testing.T, ids ...uuid.UUID) []instance.RunTree {
	t.Helper()
	got, err := f.repo.ListRunTrees(f.ctx, ids)
	require.NoError(t, err)
	return got
}

func memberIDs(tree instance.RunTree) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(tree.Members))
	for _, m := range tree.Members {
		out = append(out, m.ID)
	}
	return out
}

func newIDs(n int) []uuid.UUID {
	out := make([]uuid.UUID, n)
	for i := range out {
		out[i] = uuid.New()
	}
	return out
}

// ---------- the mark ----------

func TestWorkspaceRetention_GetReturnsTheMark(t *testing.T) {
	f := newRetentionFixture(t)
	id := f.run(t, uuid.Nil, instance.StateFailed)

	inst, err := f.insts.Get(f.ctx, id)
	require.NoError(t, err)
	assert.Nil(t, inst.WorkspaceExpiredAt)

	at := time.Date(2026, 2, 1, 10, 0, 0, 0, time.UTC)
	ok, err := markOne(f, f.ctx, id, retentionChanged, at)
	require.NoError(t, err)
	require.True(t, ok)

	inst, err = f.insts.Get(f.ctx, id)
	require.NoError(t, err)
	require.NotNil(t, inst.WorkspaceExpiredAt)
	assert.True(t, at.Equal(*inst.WorkspaceExpiredAt))
}

func TestWorkspaceRetention_MarkWritesForEndedRuns(t *testing.T) {
	at := time.Date(2026, 2, 1, 10, 0, 0, 0, time.UTC)
	for _, st := range []instance.State{instance.StateFailed, instance.StateCancelled, instance.StateCompleted} {
		for _, groupTask := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/groupTask=%v", st, groupTask), func(t *testing.T) {
				f := newRetentionFixture(t)
				id := f.run(t, uuid.Nil, st)
				if groupTask {
					id = createGroupTask(t, f.insts, id, "g", uuid.New(), "a", st)
					f.backdate(t, id)
				}
				_, before := f.stored(t, id)

				ok, err := markOne(f, f.ctx, id, retentionChanged, at)
				require.NoError(t, err)
				assert.True(t, ok)

				mark, after := f.stored(t, id)
				assert.Equal(t, timeToString(at), mark.String)
				assert.Equal(t, before, after, "the mark must not look like a change to the run")
			})
		}
	}
}

func TestWorkspaceRetention_MarkRefuses(t *testing.T) {
	at := time.Date(2026, 2, 1, 10, 0, 0, 0, time.UTC)
	for _, st := range []instance.State{
		instance.StateRunning, instance.StateWaiting, instance.StatePaused, instance.StateQueued,
	} {
		t.Run(string(st), func(t *testing.T) {
			f := newRetentionFixture(t)
			id := f.run(t, uuid.Nil, st)
			ok, err := markOne(f, f.ctx, id, retentionChanged, at)
			require.NoError(t, err)
			assert.False(t, ok)
			mark, _ := f.stored(t, id)
			assert.False(t, mark.Valid)
		})
	}
	t.Run("changed after the cutoff", func(t *testing.T) {
		f := newRetentionFixture(t)
		id := f.run(t, uuid.Nil, instance.StateFailed)
		ok, err := markOne(f, f.ctx, id, retentionChanged.Add(-time.Second), at)
		require.NoError(t, err)
		assert.False(t, ok)
		mark, _ := f.stored(t, id)
		assert.False(t, mark.Valid)
	})
	t.Run("already marked", func(t *testing.T) {
		f := newRetentionFixture(t)
		id := f.run(t, uuid.Nil, instance.StateFailed)
		_, err := markOne(f, f.ctx, id, retentionChanged, at)
		require.NoError(t, err)
		ok, err := markOne(f, f.ctx, id, retentionChanged, at.Add(time.Hour))
		require.NoError(t, err)
		assert.False(t, ok)
		mark, _ := f.stored(t, id)
		assert.Equal(t, timeToString(at), mark.String, "the first mark stands")
	})
	t.Run("no such run", func(t *testing.T) {
		f := newRetentionFixture(t)
		ok, err := markOne(f, f.ctx, uuid.New(), retentionChanged, at)
		require.NoError(t, err)
		assert.False(t, ok)
	})
}

// The mark is permanent: no other write path clears or replaces it.
func TestWorkspaceRetention_MarkSurvivesEveryOtherWrite(t *testing.T) {
	f := newRetentionFixture(t)
	id := f.run(t, uuid.Nil, instance.StateFailed)
	at := time.Date(2026, 2, 1, 10, 0, 0, 0, time.UTC)
	ok, err := markOne(f, f.ctx, id, retentionChanged, at)
	require.NoError(t, err)
	require.True(t, ok)

	queue := NewQueueRepo(f.db.DB)
	until, token, hash, by := retentionChanged, "tok", "hash", uuid.New()
	for _, w := range []struct {
		name  string
		write func() error
	}{
		{"subtree cancel", func() error { return f.insts.MarkSubtreeCancelRequested(f.ctx, id) }},
		{"variables", func() error { return f.insts.UpdateVariables(f.ctx, id, map[string]any{"a": "b"}) }},
		{"current node", func() error { return f.insts.UpdateCurrentNode(f.ctx, id, "n2") }},
		{"priority", func() error { return f.insts.UpdatePriority(f.ctx, id, instance.PriorityHigh) }},
		{"state queued", func() error { return f.insts.UpdateState(f.ctx, id, instance.StateQueued) }},
		{"queue", func() error { return queue.SetQueued(f.ctx, id, until) }},
		{"cascade pause", func() error { _, err := f.insts.MarkCascadePaused(f.ctx, id, by); return err }},
		{"claim cascade pause", func() error { _, _, err := f.insts.ClaimCascadePause(f.ctx, id, by); return err }},
		{"clear cascade pause", func() error { return f.insts.ClearCascadePause(f.ctx, id) }},
		{"restore paused", func() error {
			return f.insts.RestorePaused(f.ctx, id, instance.PauseRestore{State: instance.StateRunning})
		}},
		{"suspend", func() error { _, err := f.insts.SuspendRunning(f.ctx, id); return err }},
		{"webhook fields", func() error { return f.insts.SetWebhookFields(f.ctx, id, &token, &hash) }},
		{"webhook received", func() error { return f.insts.SetWebhookReceived(f.ctx, id, until) }},
		{"waiting", func() error { return f.insts.SetWaiting(f.ctx, id, &until) }},
		{"failed", func() error { return f.insts.SetFailed(f.ctx, id, "n2") }},
		{"completed", func() error { return f.insts.SetCompleted(f.ctx, id) }},
	} {
		require.NoError(t, w.write(), w.name)
		mark, _ := f.stored(t, id)
		require.Equal(t, timeToString(at), mark.String, w.name)
	}
}

// Every read over the shared column list carries the mark.
func TestWorkspaceRetention_SharedReadsCarryTheMark(t *testing.T) {
	f := newRetentionFixture(t)
	queue := NewQueueRepo(f.db.DB)
	at := time.Date(2026, 2, 1, 10, 0, 0, 0, time.UTC)
	mark := func(st instance.State) uuid.UUID {
		id := f.run(t, uuid.Nil, st)
		f.exec(t, `UPDATE instances SET workspace_expired_at = ? WHERE id = ?`, timeToString(at), id.String())
		return id
	}
	mark(instance.StateRunning)
	timer := mark(instance.StateWaiting)
	require.NoError(t, f.insts.SetWaiting(f.ctx, timer, &at))
	hook, token, hash := mark(instance.StateWaiting), "tok", "hash"
	require.NoError(t, f.insts.SetWebhookFields(f.ctx, hook, &token, &hash))

	for name, list := range map[string]func(context.Context) ([]instance.Instance, error){
		"running": f.insts.ListRunning,
		"timer":   queue.ListWaitingWithTimer,
		"webhook": queue.ListWaitingWithWebhook,
	} {
		got, err := list(f.ctx)
		require.NoError(t, err, name)
		require.Len(t, got, 1, name)
		require.NotNil(t, got[0].WorkspaceExpiredAt, name)
		assert.True(t, at.Equal(*got[0].WorkspaceExpiredAt), name)
	}
}

// ---------- run trees ----------

func TestWorkspaceRetention_TreeFromAGrandchild(t *testing.T) {
	f := newRetentionFixture(t)
	root := f.run(t, uuid.Nil, instance.StateFailed)
	child := f.run(t, root, instance.StateCompleted)
	sibling := f.run(t, root, instance.StatePaused)
	grand := f.run(t, child, instance.StateCancelled)
	f.run(t, uuid.Nil, instance.StateRunning) // another tree: not returned
	at := time.Date(2026, 2, 1, 10, 0, 0, 0, time.UTC)
	_, err := f.db.DB.Exec(`UPDATE instances SET workspace_expired_at = ? WHERE id = ?`, timeToString(at), uuidToString(child))
	require.NoError(t, err)

	trees := f.trees(t, grand)
	require.Len(t, trees, 1)
	assert.False(t, trees[0].Held)
	ids := memberIDs(trees[0])
	assert.ElementsMatch(t, []uuid.UUID{root, child, sibling, grand}, ids)
	assert.Equal(t, root, ids[0])
	pos := map[uuid.UUID]int{}
	for i, m := range trees[0].Members {
		pos[m.ID] = i
		inst, err := f.insts.Get(f.ctx, m.ID)
		require.NoError(t, err)
		assert.Equal(t, inst.State, m.State)
		assert.Equal(t, inst.WorkflowName, m.WorkflowName)
		assert.True(t, retentionChanged.Equal(m.UpdatedAt))
		assert.Equal(t, inst.WorkspaceExpiredAt, m.ExpiredAt)
	}
	assert.Less(t, pos[child], pos[grand])
	assert.NotNil(t, trees[0].Members[pos[child]].ExpiredAt)
}

// Ancestors come first even when a descendant's row was stored first.
func TestWorkspaceRetention_TreeOrderIgnoresStorageOrder(t *testing.T) {
	f := newRetentionFixture(t)
	const depth = 8
	want := newIDs(depth)
	for i := depth - 1; i >= 0; i-- {
		link := instance.SpawnLink{}
		if i > 0 {
			link = instance.SpawnLink{ParentInstanceID: want[i-1], ParentNodeID: "n", Mode: instance.SpawnModeFireAndForget}
		}
		inst := newLinkedInstance(link)
		inst.ID = want[i]
		inst.State = instance.StateFailed
		require.NoError(t, f.insts.Create(f.ctx, inst))
	}
	trees := f.trees(t, want[4])
	require.Len(t, trees, 1)
	assert.Equal(t, want, memberIDs(trees[0]))
}

func TestWorkspaceRetention_TreeIncludesGroupTasks(t *testing.T) {
	f := newRetentionFixture(t)
	root := f.run(t, uuid.Nil, instance.StateFailed)
	task := createGroupTask(t, f.insts, root, "g", uuid.New(), "a", instance.StateFailed)
	trees := f.trees(t, root)
	require.Len(t, trees, 1)
	assert.Equal(t, []uuid.UUID{root, task}, memberIDs(trees[0]))
}

// Two ids of one tree give one tree, in one chunk or in different ones, and a
// tree wider than a chunk comes back whole.
func TestWorkspaceRetention_TreesMergeAcrossChunks(t *testing.T) {
	f := newRetentionFixture(t)
	root := f.run(t, uuid.Nil, instance.StateFailed)
	first, second := f.run(t, root, instance.StateFailed), f.run(t, root, instance.StateFailed)

	trees := f.trees(t, first, second, first)
	require.Len(t, trees, 1)
	assert.Len(t, trees[0].Members, 3)

	ids := []uuid.UUID{first}
	for i := 0; i < 600; i++ {
		ids = append(ids, f.run(t, uuid.Nil, instance.StateFailed))
	}
	wide := ids[1]
	for i := 0; i < 600; i++ {
		f.run(t, wide, instance.StateFailed)
	}
	trees = f.trees(t, append(ids, second)...)
	require.Len(t, trees, 601)
	seen := map[uuid.UUID]int{}
	for _, tree := range trees {
		assert.False(t, tree.Held)
		seen[tree.Members[0].ID] = len(tree.Members)
	}
	assert.Len(t, seen, 601, "one tree per root")
	assert.Equal(t, 3, seen[root])
	assert.Equal(t, 601, seen[wide])
}

func TestWorkspaceRetention_TreeHeldUntilGroupRunsAreDone(t *testing.T) {
	for _, st := range []instance.GroupRunState{
		instance.GroupRunLaunching, instance.GroupRunRunning, instance.GroupRunDecided,
		instance.GroupRunGathering, instance.GroupRunResolvingConflicts, instance.GroupRunDone,
	} {
		t.Run(string(st), func(t *testing.T) {
			f := newRetentionFixture(t)
			root := f.run(t, uuid.Nil, instance.StateFailed)
			child := f.run(t, root, instance.StateFailed)
			f.run(t, root, instance.StateFailed)
			run := mustCreateRun(t, NewGroupRunRepo(f.db.DB), sampleGroupRun(child, "g", "a"))
			f.exec(t, `UPDATE group_runs SET state = ? WHERE id = ?`, string(st), run.ID.String())

			trees := f.trees(t, root)
			require.Len(t, trees, 1)
			assert.Equal(t, st != instance.GroupRunDone, trees[0].Held)
			assert.Len(t, trees[0].Members, 3)
		})
	}
	// An earlier attempt that is done does not release a later one that is not.
	t.Run("two attempts", func(t *testing.T) {
		f := newRetentionFixture(t)
		root := f.run(t, uuid.Nil, instance.StateFailed)
		groups := NewGroupRunRepo(f.db.DB)
		done := mustCreateRun(t, groups, sampleGroupRun(root, "g", "a"))
		f.exec(t, `UPDATE group_runs SET state = 'done' WHERE id = ?`, done.ID.String())
		again := sampleGroupRun(root, "g", "a")
		again.Attempt = 2
		mustCreateRun(t, groups, again)
		trees := f.trees(t, root)
		require.Len(t, trees, 1)
		assert.True(t, trees[0].Held)
		assert.Len(t, trees[0].Members, 1)
	})
}

func TestWorkspaceRetention_TreeHeldWhenUnresolvable(t *testing.T) {
	t.Run("missing parent row", func(t *testing.T) {
		f := newRetentionFixture(t)
		orphan := f.run(t, uuid.New(), instance.StateFailed)
		child := f.run(t, orphan, instance.StateFailed)
		trees := f.trees(t, child)
		require.Len(t, trees, 1)
		assert.True(t, trees[0].Held)
		assert.Equal(t, []uuid.UUID{orphan, child}, memberIDs(trees[0]))
	})
	t.Run("two-row cycle", func(t *testing.T) {
		f := newRetentionFixture(t)
		a := f.run(t, uuid.Nil, instance.StateFailed)
		b := f.run(t, a, instance.StateFailed)
		f.exec(t, `UPDATE instances SET parent_instance_id = ? WHERE id = ?`, b.String(), a.String())
		below := f.run(t, b, instance.StateFailed)
		trees := f.trees(t, below, a, b)
		require.Len(t, trees, 1, "one tree however it is entered")
		assert.True(t, trees[0].Held)
		assert.ElementsMatch(t, []uuid.UUID{a, b, below}, memberIDs(trees[0]))
	})
	t.Run("own parent", func(t *testing.T) {
		f := newRetentionFixture(t)
		a := f.run(t, uuid.Nil, instance.StateFailed)
		f.exec(t, `UPDATE instances SET parent_instance_id = id WHERE id = ?`, a.String())
		trees := f.trees(t, a)
		require.Len(t, trees, 1)
		assert.True(t, trees[0].Held)
		assert.Equal(t, []uuid.UUID{a}, memberIDs(trees[0]))
	})
	// One damaged row holds its own tree and leaves the others readable.
	for _, column := range []string{"updated_at", "workspace_expired_at"} {
		t.Run("unreadable "+column, func(t *testing.T) {
			f := newRetentionFixture(t)
			root := f.run(t, uuid.Nil, instance.StateFailed)
			child := f.run(t, root, instance.StateFailed)
			other := f.run(t, uuid.Nil, instance.StateFailed)
			f.exec(t, `UPDATE instances SET `+column+` = 'garbage' WHERE id = ?`, child.String())
			trees := f.trees(t, root, other)
			require.Len(t, trees, 2)
			assert.True(t, trees[0].Held)
			assert.Equal(t, []uuid.UUID{root, child}, memberIDs(trees[0]))
			assert.False(t, trees[1].Held)
		})
	}
	t.Run("unreadable id", func(t *testing.T) {
		f := newRetentionFixture(t)
		root := f.run(t, uuid.Nil, instance.StateFailed)
		f.exec(t, `INSERT INTO instances (id, owner_id, workflow_name, workflow_snapshot, state, parent_instance_id)
			VALUES ('garbage', ?, 'wf', '{}', 'failed', ?)`, spawnTestOwner, root.String())
		trees := f.trees(t, root)
		require.Len(t, trees, 1)
		assert.True(t, trees[0].Held)
		assert.Equal(t, []uuid.UUID{root}, memberIDs(trees[0]))
	})
}

func TestWorkspaceRetention_TreesOfNothing(t *testing.T) {
	f := newRetentionFixture(t)
	assert.Empty(t, f.trees(t))
	assert.Empty(t, f.trees(t, uuid.New()), "an id without a run has no tree")
}

// The walk must use the indexes: instances rows hold large JSON values.
func TestWorkspaceRetention_LookupsDoNotScanInstances(t *testing.T) {
	f := newRetentionFixture(t)
	for name, tc := range map[string]struct{ query, wantIndex string }{
		"climb":    {climbRunsSQL(3), "sqlite_autoindex_instances_1"},
		"descend":  {descendRunsSQL(3), "idx_instances_parent"},
		"known":    {knownRunsSQL(3), "sqlite_autoindex_instances_1"},
		"reserved": {reservedRunsSQL(3), "sqlite_autoindex_group_tasks"},
	} {
		t.Run(name, func(t *testing.T) {
			rows, err := f.db.DB.QueryContext(f.ctx, `EXPLAIN QUERY PLAN `+tc.query, "a", "b", "c")
			require.NoError(t, err)
			defer rows.Close()
			var plan []string
			for rows.Next() {
				var id, parent, unused int
				var detail string
				require.NoError(t, rows.Scan(&id, &parent, &unused, &detail))
				plan = append(plan, detail)
				if strings.HasPrefix(detail, "SCAN") {
					assert.Contains(t, []string{"SCAN up", "SCAN down"}, detail, "only the walk's own queue may be scanned")
				}
			}
			require.NoError(t, rows.Err())
			t.Log("\n" + strings.Join(plan, "\n"))
			assert.Contains(t, strings.Join(plan, "\n"), tc.wantIndex)
		})
	}
}

// ---------- known ids ----------

func TestWorkspaceRetention_KnownWorkspaceIDs(t *testing.T) {
	f := newRetentionFixture(t)
	root := f.run(t, uuid.Nil, instance.StateFailed)
	running := f.run(t, uuid.Nil, instance.StateRunning)
	// A launched task has a run row, so it is a run and not only reserved.
	launched := createGroupTask(t, f.insts, root, "g1", uuid.New(), "a", instance.StateQueued)
	pending := mustCreateRun(t, NewGroupRunRepo(f.db.DB), sampleGroupRun(root, "g2", "a")).Tasks[0].ChildInstanceID

	ids := newIDs(2500)
	ids[0], ids[1200], ids[2499], ids[1700] = root, running, launched, pending
	runs, reserved, err := f.repo.KnownWorkspaceIDs(f.ctx, ids)
	require.NoError(t, err)
	assert.Equal(t, map[uuid.UUID]bool{root: true, running: true, launched: true}, runs)
	assert.Equal(t, map[uuid.UUID]bool{pending: true}, reserved)

	runs, reserved, err = f.repo.KnownWorkspaceIDs(f.ctx, nil)
	require.NoError(t, err)
	assert.Empty(t, runs)
	assert.Empty(t, reserved)
}

// ---------- the notice ----------

func TestWorkspaceRetention_NoticeLifecycle(t *testing.T) {
	f := newRetentionFixture(t)
	got, err := f.repo.GetExpiryNotice(f.ctx)
	require.NoError(t, err)
	assert.Nil(t, got)

	first := instance.ExpiryNotice{NoticedAt: retentionChanged, RetentionDays: 7}
	require.NoError(t, f.repo.SaveExpiryNotice(f.ctx, first, expiringNotif("first")))
	got, err = f.repo.GetExpiryNotice(f.ctx)
	require.NoError(t, err)
	assert.Equal(t, &first, got)

	require.NoError(t, f.repo.SetExpiryNoticeDays(f.ctx, 30))
	got, err = f.repo.GetExpiryNotice(f.ctx)
	require.NoError(t, err)
	assert.Equal(t, &instance.ExpiryNotice{NoticedAt: retentionChanged, RetentionDays: 30}, got)

	second := instance.ExpiryNotice{NoticedAt: retentionChanged.Add(48 * time.Hour), RetentionDays: 5}
	require.NoError(t, f.repo.SaveExpiryNotice(f.ctx, second, expiringNotif("second")))
	got, err = f.repo.GetExpiryNotice(f.ctx)
	require.NoError(t, err)
	assert.Equal(t, &second, got)

	alerts, err := NewNotificationRepo(f.db.DB).List(f.ctx, notification.ListFilters{})
	require.NoError(t, err)
	var messages []string
	for _, a := range alerts {
		messages = append(messages, a.Message)
	}
	assert.ElementsMatch(t, []string{"first", "second"}, messages)

	require.NoError(t, f.repo.ClearExpiryNotice(f.ctx))
	require.NoError(t, f.repo.ClearExpiryNotice(f.ctx), "clearing nothing is fine")
	got, err = f.repo.GetExpiryNotice(f.ctx)
	require.NoError(t, err)
	assert.Nil(t, got)

	require.NoError(t, f.repo.SetExpiryNoticeDays(f.ctx, 30))
	got, err = f.repo.GetExpiryNotice(f.ctx)
	require.NoError(t, err)
	assert.Nil(t, got, "changing the days must not make a notice nobody was given")
}

func TestWorkspaceRetention_FailedSaveKeepsTheStoredNotice(t *testing.T) {
	f := newRetentionFixture(t)
	used := expiringNotif("first")
	first := instance.ExpiryNotice{NoticedAt: retentionChanged, RetentionDays: 7}
	require.NoError(t, f.repo.SaveExpiryNotice(f.ctx, first, used))

	badType := expiringNotif("bad type")
	badType.Type = "no_such_type"
	next := instance.ExpiryNotice{NoticedAt: retentionChanged.Add(time.Hour), RetentionDays: 3}
	zeroDays := instance.ExpiryNotice{NoticedAt: next.NoticedAt}
	for name, tc := range map[string]struct {
		notice instance.ExpiryNotice
		alert  *notification.Notification
	}{
		"refused type": {next, badType},
		"used id":      {next, used},
		"no alert":     {next, nil},
		"zero days":    {zeroDays, expiringNotif("zero")},
	} {
		require.Error(t, f.repo.SaveExpiryNotice(f.ctx, tc.notice, tc.alert), name)
		got, err := f.repo.GetExpiryNotice(f.ctx)
		require.NoError(t, err, name)
		assert.Equal(t, &first, got, name)
	}
	require.Error(t, f.repo.SetExpiryNoticeDays(f.ctx, 0))
	var alerts int
	require.NoError(t, f.db.DB.QueryRow(`SELECT COUNT(*) FROM notifications`).Scan(&alerts))
	assert.Equal(t, 1, alerts)
}

// ---------- failures and the migration ----------

// A storage failure must never look like "no run", "no tree" or "no notice".
func TestWorkspaceRetention_StorageFailuresSurface(t *testing.T) {
	f := newRetentionFixture(t)
	id := f.run(t, uuid.Nil, instance.StateFailed)
	require.NoError(t, f.db.DB.Close())
	for name, call := range map[string]func() error{
		"mark": func() error {
			_, err := markOne(f, f.ctx, id, retentionChanged, retentionChanged)
			return err
		},
		"known": func() error { _, _, err := f.repo.KnownWorkspaceIDs(f.ctx, []uuid.UUID{id}); return err },
		"trees": func() error { _, err := f.repo.ListRunTrees(f.ctx, []uuid.UUID{id}); return err },
		"get":   func() error { _, err := f.repo.GetExpiryNotice(f.ctx); return err },
		"save": func() error {
			return f.repo.SaveExpiryNotice(f.ctx, instance.ExpiryNotice{NoticedAt: retentionChanged, RetentionDays: 7}, expiringNotif("x"))
		},
		"days":  func() error { return f.repo.SetExpiryNoticeDays(f.ctx, 7) },
		"clear": func() error { return f.repo.ClearExpiryNotice(f.ctx) },
	} {
		assert.Error(t, call(), name)
	}
}

func TestWorkspaceRetention_Migration045(t *testing.T) {
	db := openAtVersion(t, 44)
	id := seedInstance(t, testDB{DB: db}, localUserID(t), "failed")
	require.NoError(t, RunMigrations(db))
	inst, err := NewInstanceRepo(db).Get(context.Background(), id)
	require.NoError(t, err)
	assert.Nil(t, inst.WorkspaceExpiredAt, "existing runs are not expired")

	down, err := os.ReadFile("migrations/045_workspace_expiry.down.sql")
	require.NoError(t, err)
	_, err = db.Exec(string(down))
	require.NoError(t, err)
	var tables, columns int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'workspace_expiry_notice'`).Scan(&tables))
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('instances') WHERE name = 'workspace_expired_at'`).Scan(&columns))
	assert.Equal(t, 0, tables)
	assert.Equal(t, 1, columns, "down keeps added columns")
}

// markOne expires the tree of id, which in these tests is id alone.
func markOne(f retentionFixture, ctx context.Context, id uuid.UUID, cutoff, at time.Time) (bool, error) {
	wrote := false
	ok, err := f.repo.ExpireRunTree(ctx, id, cutoff, at, func(tree instance.RunTree) bool {
		for _, m := range tree.Members {
			wrote = wrote || m.ExpiredAt == nil
		}
		return true
	})
	return ok && wrote, err
}

// One member that cannot be written means none is: the predicate is in each
// write, whatever allow said about the tree.
func TestWorkspaceRetention_ExpireRunTreeIsAllOrNothing(t *testing.T) {
	f := newRetentionFixture(t)
	root := f.run(t, uuid.Nil, instance.StateFailed)
	done := f.run(t, root, instance.StateCompleted)
	paused := f.run(t, root, instance.StatePaused)

	ok, err := f.repo.ExpireRunTree(f.ctx, done, retentionChanged, retentionChanged, func(instance.RunTree) bool { return true })
	require.NoError(t, err)
	assert.False(t, ok)
	for _, id := range []uuid.UUID{root, done, paused} {
		mark, _ := f.stored(t, id)
		assert.False(t, mark.Valid, id)
	}
}
