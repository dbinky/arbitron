package main

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type pauseHoldRoot struct {
	ds           *domainStack
	root         string
	workspaceDir string
	configPath   string
	flagPath     string
}

func newPauseHoldRoot(t *testing.T) *pauseHoldRoot {
	t.Helper()
	root := t.TempDir()
	workspaceDir := filepath.Join(root, "workspaces")
	require.NoError(t, os.MkdirAll(workspaceDir, 0o700))
	flagPath := filepath.Join(root, "maintenance-hold")
	require.NoError(t, os.WriteFile(flagPath, []byte("held\n"), 0o600))
	configPath := maintenanceHoldConfig(t, root, workspaceDir, flagPath)
	pinSinkRootEnv(t)
	ds, err := initStartedDomain(context.Background(), configPath)
	require.NoError(t, err)
	t.Cleanup(func() { ds.Close(context.Background()) })
	return &pauseHoldRoot{
		ds:           ds,
		root:         root,
		workspaceDir: workspaceDir,
		configPath:   configPath,
		flagPath:     flagPath,
	}
}

func reopenPauseHoldRoot(t *testing.T, prev *pauseHoldRoot) *domainStack {
	t.Helper()
	prev.ds.Close(context.Background())
	pinSinkRootEnv(t)
	ds, err := initStartedDomain(context.Background(), prev.configPath)
	require.NoError(t, err)
	t.Cleanup(func() { ds.Close(context.Background()) })
	return ds
}

func createPauseHoldUser(t *testing.T, ds *domainStack, name string, role identity.Role) uuid.UUID {
	t.Helper()
	id := uuid.New()
	require.NoError(t, ds.userRepo.Create(context.Background(), &instance.User{
		ID:       id,
		Username: name,
		Role:     role,
	}))
	return id
}

type pauseHoldRunSpec struct {
	owner       uuid.UUID
	state       instance.State
	department  string
	visibility  instance.Visibility
	parent      *uuid.UUID
	queuedAt    *time.Time
	waitingTill *time.Time
}

func seedPauseHoldRun(t *testing.T, ds *domainStack, spec pauseHoldRunSpec) uuid.UUID {
	t.Helper()
	run := &instance.Instance{
		ID:               uuid.New(),
		OwnerID:          spec.owner,
		WorkflowName:     "pause-hold-engine-root",
		State:            spec.state,
		Priority:         instance.PriorityNormal,
		Department:       spec.department,
		Visibility:       spec.visibility,
		QueuedAt:         spec.queuedAt,
		WaitingUntil:     spec.waitingTill,
		ModelPins:        map[string]string{},
		ModelPinsVersion: instance.ModelPinsVersionSnapshot,
	}
	if spec.parent != nil {
		p := *spec.parent
		node := "spawn-node"
		run.ParentInstanceID = &p
		run.ParentNodeID = &node
		run.SpawnMode = instance.SpawnModeWaitForChild
		run.SpawnDepth = 1
	}
	require.NoError(t, ds.instanceRepo.Create(context.Background(), run))
	if spec.waitingTill != nil {
		require.NoError(t, ds.instanceRepo.SetWaiting(context.Background(), run.ID, spec.waitingTill))
		if spec.state != instance.StateWaiting {
			require.NoError(t, ds.instanceRepo.UpdateState(context.Background(), run.ID, spec.state))
		}
	}
	return run.ID
}

type pauseHoldRow struct {
	State        string
	PauseHold    sql.NullString
	PausedBy     sql.NullString
	PausedFrom   sql.NullString
	QueuedAt     sql.NullString
	WaitingUntil sql.NullString
	FailedNodeID sql.NullString
	CompletedAt  sql.NullString
	UpdatedAt    string
}

func readPauseHoldRow(t *testing.T, ds *domainStack, id uuid.UUID) pauseHoldRow {
	t.Helper()
	var row pauseHoldRow
	require.NoError(t, ds.db.QueryRow(
		`SELECT state, pause_hold, paused_by_instance_id, paused_from_state, queued_at,
		        waiting_until, failed_node_id, completed_at, updated_at
		   FROM instances WHERE id = ?`, id.String(),
	).Scan(
		&row.State, &row.PauseHold, &row.PausedBy, &row.PausedFrom, &row.QueuedAt,
		&row.WaitingUntil, &row.FailedNodeID, &row.CompletedAt, &row.UpdatedAt,
	))
	return row
}

func setPauseHoldUpdatedAt(t *testing.T, ds *domainStack, id uuid.UUID, at time.Time) {
	t.Helper()
	_, err := ds.db.Exec(`UPDATE instances SET updated_at = ? WHERE id = ?`,
		at.UTC().Format("2006-01-02T15:04:05Z"), id.String())
	require.NoError(t, err)
}

func interventionActions(t *testing.T, ds *domainStack, ctx context.Context, id uuid.UUID) []string {
	t.Helper()
	rows, err := ds.eng.GetInterventions(ctx, id)
	require.NoError(t, err)
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.Action)
	}
	return out
}

func TestPauseHoldEngine_Root(t *testing.T) {
	ctx := context.Background()
	fixtureAt := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)

	t.Run("named pause and resume with timer, repause and refusals", func(t *testing.T) {
		h := newPauseHoldRoot(t)
		ds := h.ds
		owner := createPauseHoldUser(t, ds, "pause-owner", identity.RoleUser)
		admin := adminCtxForLocalUser(t, ds)
		future := time.Now().Add(time.Hour)

		run := seedPauseHoldRun(t, ds, pauseHoldRunSpec{
			owner: owner, state: instance.StateWaiting, waitingTill: &future,
		})
		require.NoError(t, ds.eng.PauseHold(admin, run, "hold-wait"))
		paused := readPauseHoldRow(t, ds, run)
		assert.Equal(t, string(instance.StatePaused), paused.State)
		assert.Equal(t, sql.NullString{String: "hold-wait", Valid: true}, paused.PauseHold)
		assert.False(t, paused.PausedBy.Valid, "a named pause clears any stale cascade marker")
		assert.False(t, paused.PausedFrom.Valid, "a named pause clears any stale saved state")
		assert.True(t, paused.WaitingUntil.Valid)
		assert.Equal(t, []string{instance.ActionPause}, interventionActions(t, ds, admin, run))

		setPauseHoldUpdatedAt(t, ds, run, fixtureAt)
		beforeWrongKey := readPauseHoldRow(t, ds, run)
		err := ds.eng.ResumeHold(admin, run, "wrong-key")
		require.ErrorIs(t, err, engine.ErrPauseHoldReplaced)
		assert.ErrorIs(t, err, instance.ErrNotPaused)
		assert.Equal(t, beforeWrongKey, readPauseHoldRow(t, ds, run), "the wrong key leaves the pause intact")

		require.NoError(t, ds.eng.ResumeHold(admin, run, "hold-wait"))
		resumed := readPauseHoldRow(t, ds, run)
		assert.Equal(t, string(instance.StateWaiting), resumed.State)
		assert.False(t, resumed.PauseHold.Valid)
		assert.Equal(t, beforeWrongKey.WaitingUntil, resumed.WaitingUntil, "the future timer still waits")
		assert.Equal(t, []string{instance.ActionPause, instance.ActionResume}, interventionActions(t, ds, admin, run))

		// Plain repause replaces the key without changing the timestamp.
		repaused := seedPauseHoldRun(t, ds, pauseHoldRunSpec{
			owner: owner, state: instance.StateWaiting, waitingTill: &future,
		})
		require.NoError(t, ds.eng.PauseHold(admin, repaused, "first-key"))
		setPauseHoldUpdatedAt(t, ds, repaused, fixtureAt)
		require.NoError(t, ds.eng.Pause(admin, repaused))
		row := readPauseHoldRow(t, ds, repaused)
		assert.Equal(t, string(instance.StatePaused), row.State)
		assert.False(t, row.PauseHold.Valid, "a plain repause drops the key")
		assert.Equal(t, fixtureAt.UTC().Format("2006-01-02T15:04:05Z"), row.UpdatedAt,
			"the plain repause leaves updated_at unchanged")

		err = ds.eng.ResumeHold(admin, repaused, "first-key")
		require.ErrorIs(t, err, engine.ErrPauseHoldReplaced)
		assert.ErrorIs(t, err, instance.ErrNotPaused)
		assert.Equal(t, row, readPauseHoldRow(t, ds, repaused))
		require.NoError(t, ds.eng.Resume(admin, repaused))
		assert.Equal(t, string(instance.StateWaiting), readPauseHoldRow(t, ds, repaused).State,
			"a plain resume still restores the run")

		alreadyPaused := seedPauseHoldRun(t, ds, pauseHoldRunSpec{
			owner: owner, state: instance.StatePaused, waitingTill: &future,
		})
		setPauseHoldUpdatedAt(t, ds, alreadyPaused, fixtureAt)
		beforeAlreadyPaused := readPauseHoldRow(t, ds, alreadyPaused)
		err = ds.eng.PauseHold(admin, alreadyPaused, "refused")
		require.ErrorIs(t, err, instance.ErrNotRunning)
		assert.Equal(t, beforeAlreadyPaused, readPauseHoldRow(t, ds, alreadyPaused))

		cancelled := seedPauseHoldRun(t, ds, pauseHoldRunSpec{
			owner: owner, state: instance.StateCancelled,
		})
		setPauseHoldUpdatedAt(t, ds, cancelled, fixtureAt)
		beforeCancelled := readPauseHoldRow(t, ds, cancelled)
		err = ds.eng.ResumeHold(admin, cancelled, "refused")
		require.ErrorIs(t, err, instance.ErrNotPaused)
		assert.Equal(t, beforeCancelled, readPauseHoldRow(t, ds, cancelled))
	})

	t.Run("keyed cascade survives reopen and preserves queue ordering", func(t *testing.T) {
		h := newPauseHoldRoot(t)
		ds := h.ds
		owner := createPauseHoldUser(t, ds, "cascade-owner", identity.RoleUser)
		admin := adminCtxForLocalUser(t, ds)
		future := time.Now().Add(time.Hour)

		parent := seedPauseHoldRun(t, ds, pauseHoldRunSpec{
			owner: owner, state: instance.StateWaiting, waitingTill: &future,
		})
		t1 := time.Now().Add(-3 * time.Hour).UTC().Truncate(time.Second)
		child1 := seedPauseHoldRun(t, ds, pauseHoldRunSpec{
			owner: owner, state: instance.StateQueued, parent: &parent, queuedAt: &t1,
		})
		peerAt := time.Now().Add(-2 * time.Hour).UTC().Truncate(time.Second)
		peer := seedPauseHoldRun(t, ds, pauseHoldRunSpec{
			owner: owner, state: instance.StateQueued, queuedAt: &peerAt,
		})

		// Recreate an earlier cascade pause on child1, then move the parent
		// through failure and back to waiting without resuming child1.
		require.NoError(t, ds.eng.Pause(admin, parent))
		earlyChild := readPauseHoldRow(t, ds, child1)
		assert.Equal(t, string(instance.StatePaused), earlyChild.State)
		assert.Equal(t, sql.NullString{String: parent.String(), Valid: true}, earlyChild.PausedBy)
		assert.Equal(t, sql.NullString{String: string(instance.StateQueued), Valid: true}, earlyChild.PausedFrom)
		assert.False(t, earlyChild.PauseHold.Valid)
		require.NoError(t, ds.instanceRepo.SetFailed(ctx, parent, "failed-node"))
		require.NoError(t, ds.instanceRepo.UpdateState(ctx, parent, instance.StateWaiting))

		t2 := time.Now().Add(-1 * time.Hour).UTC().Truncate(time.Second)
		child2 := seedPauseHoldRun(t, ds, pauseHoldRunSpec{
			owner: owner, state: instance.StateQueued, parent: &parent, queuedAt: &t2,
		})
		setPauseHoldUpdatedAt(t, ds, child1, fixtureAt)
		child1Before := readPauseHoldRow(t, ds, child1)

		require.NoError(t, ds.eng.PauseHold(admin, parent, "cascade-hold"))
		parentRow := readPauseHoldRow(t, ds, parent)
		assert.Equal(t, sql.NullString{String: "cascade-hold", Valid: true}, parentRow.PauseHold)
		child2Row := readPauseHoldRow(t, ds, child2)
		assert.Equal(t, string(instance.StatePaused), child2Row.State)
		assert.Equal(t, sql.NullString{String: "cascade-hold", Valid: true}, child2Row.PauseHold)
		assert.Equal(t, sql.NullString{String: parent.String(), Valid: true}, child2Row.PausedBy)
		assert.Equal(t, sql.NullString{String: string(instance.StateQueued), Valid: true}, child2Row.PausedFrom)
		assert.Equal(t, child1Before, readPauseHoldRow(t, ds, child1),
			"the earlier paused child keeps its key, marker, saved state, queue time and timestamp")

		// Close and reopen on the same config and SQLite file, with the queue
		// hold file still present.
		ds2 := reopenPauseHoldRoot(t, h)
		require.FileExists(t, h.flagPath)
		admin2 := adminCtxForLocalUser(t, ds2)
		reopenedChild2 := readPauseHoldRow(t, ds2, child2)
		assert.Equal(t, sql.NullString{String: "cascade-hold", Valid: true}, reopenedChild2.PauseHold,
			"the fresh stack sees the stored key")
		assert.Equal(t, sql.NullString{String: parent.String(), Valid: true}, reopenedChild2.PausedBy,
			"the fresh stack sees the stored marker")

		setPauseHoldUpdatedAt(t, ds2, child2, fixtureAt)
		child2Before := readPauseHoldRow(t, ds2, child2)
		err := ds2.eng.ResumeHold(admin2, child2, "cascade-hold")
		require.ErrorIs(t, err, engine.ErrPauseHoldReplaced)
		assert.ErrorIs(t, err, instance.ErrNotPaused)
		assert.Equal(t, child2Before, readPauseHoldRow(t, ds2, child2))
		assert.Equal(t, string(instance.StatePaused), readPauseHoldRow(t, ds2, parent).State,
			"the ancestor's pause is intact")

		require.NoError(t, ds2.eng.ResumeHold(admin2, parent, "cascade-hold"))
		assert.Equal(t, string(instance.StateWaiting), readPauseHoldRow(t, ds2, parent).State)
		restoredChild2 := readPauseHoldRow(t, ds2, child2)
		assert.Equal(t, string(instance.StateQueued), restoredChild2.State)
		assert.False(t, restoredChild2.PauseHold.Valid)
		assert.False(t, restoredChild2.PausedBy.Valid)
		assert.False(t, restoredChild2.PausedFrom.Valid)
		require.True(t, restoredChild2.QueuedAt.Valid)
		gotT2, err := time.Parse(time.RFC3339, restoredChild2.QueuedAt.String)
		require.NoError(t, err)
		assert.True(t, t2.Equal(gotT2), "the newly paused child returns at its original queue timestamp")
		assert.Equal(t, child1Before, readPauseHoldRow(t, ds2, child1),
			"the earlier child is untouched by the later keyed resume")

		require.NoError(t, ds2.eng.Resume(admin2, child1))
		restoredChild1 := readPauseHoldRow(t, ds2, child1)
		assert.Equal(t, string(instance.StateQueued), restoredChild1.State)
		assert.False(t, restoredChild1.PauseHold.Valid)
		assert.False(t, restoredChild1.PausedBy.Valid)
		require.True(t, restoredChild1.QueuedAt.Valid)
		gotT1, err := time.Parse(time.RFC3339, restoredChild1.QueuedAt.String)
		require.NoError(t, err)
		assert.True(t, t1.Equal(gotT1), "a direct plain resume returns the earlier child at its original timestamp")

		positions, err := ds2.queueMgr.QueuePositions(ctx)
		require.NoError(t, err)
		assert.Equal(t, 1, positions[child1])
		assert.Equal(t, 2, positions[peer])
		assert.Equal(t, 3, positions[child2])
		require.FileExists(t, h.flagPath, "the admission hold stayed in place across both boots")
	})

	t.Run("department lead authorization on parent and linked child", func(t *testing.T) {
		h := newPauseHoldRoot(t)
		ds := h.ds
		parentOwner := createPauseHoldUser(t, ds, "parent-owner", identity.RoleUser)
		childOwner := createPauseHoldUser(t, ds, "child-owner", identity.RoleUser)
		admin := adminCtxForLocalUser(t, ds)
		leadID := createPauseHoldUser(t, ds, "eng-lead", identity.RoleUser)
		lead := identity.WithIdentity(context.Background(), identity.Identity{
			UserID:         leadID,
			Username:       "eng-lead",
			Role:           identity.RoleUser,
			Departments:    []string{"eng", "finance"},
			LedDepartments: []string{"eng"},
		})
		future := time.Now().Add(time.Hour)

		parent := seedPauseHoldRun(t, ds, pauseHoldRunSpec{
			owner: parentOwner, state: instance.StateWaiting, waitingTill: &future,
			department: "eng", visibility: instance.VisibilityDepartment,
		})
		child := seedPauseHoldRun(t, ds, pauseHoldRunSpec{
			owner: childOwner, state: instance.StateQueued, parent: &parent,
			department: "finance", visibility: instance.VisibilityDepartment,
		})
		setPauseHoldUpdatedAt(t, ds, child, fixtureAt)
		childOriginal := readPauseHoldRow(t, ds, child)

		require.NoError(t, ds.eng.PauseHold(lead, parent, "lead-key"))
		assert.Equal(t, string(instance.StatePaused), readPauseHoldRow(t, ds, parent).State)
		assert.Equal(t, childOriginal, readPauseHoldRow(t, ds, child),
			"the lead's keyed pause cannot pause a child it is not authorized on")
		assert.Equal(t, []string{instance.ActionPause}, interventionActions(t, ds, admin, parent))

		require.NoError(t, ds.eng.ResumeHold(lead, parent, "lead-key"))
		assert.Equal(t, string(instance.StateWaiting), readPauseHoldRow(t, ds, parent).State)
		assert.Equal(t, childOriginal, readPauseHoldRow(t, ds, child),
			"the lead's keyed resume cannot restore a child it is not authorized on")
		assert.Equal(t, []string{instance.ActionPause, instance.ActionResume},
			interventionActions(t, ds, admin, parent))

		// Independently: the admin creates a keyed cascade pause on the parent
		// and child; the lead's keyed resume reaches the parent but not the
		// unauthorized child.
		parent2 := seedPauseHoldRun(t, ds, pauseHoldRunSpec{
			owner: parentOwner, state: instance.StateWaiting, waitingTill: &future,
			department: "eng", visibility: instance.VisibilityDepartment,
		})
		child2 := seedPauseHoldRun(t, ds, pauseHoldRunSpec{
			owner: childOwner, state: instance.StateQueued, parent: &parent2,
			department: "finance", visibility: instance.VisibilityDepartment,
		})
		require.NoError(t, ds.eng.PauseHold(admin, parent2, "admin-key"))
		assert.Equal(t, sql.NullString{String: "admin-key", Valid: true},
			readPauseHoldRow(t, ds, parent2).PauseHold)
		child2Paused := readPauseHoldRow(t, ds, child2)
		assert.Equal(t, sql.NullString{String: "admin-key", Valid: true}, child2Paused.PauseHold,
			"the admin's keyed cascade stamps the matching key on the child")
		assert.Equal(t, sql.NullString{String: parent2.String(), Valid: true}, child2Paused.PausedBy,
			"the admin's keyed cascade stamps the ancestor marker on the child")
		child2InterventionsBefore := interventionActions(t, ds, admin, child2)

		setPauseHoldUpdatedAt(t, ds, child2, fixtureAt)
		child2Before := readPauseHoldRow(t, ds, child2)
		require.NoError(t, ds.eng.ResumeHold(lead, parent2, "admin-key"))
		assert.Equal(t, string(instance.StateWaiting), readPauseHoldRow(t, ds, parent2).State,
			"the lead resumes the department parent")
		assert.Equal(t, child2Before, readPauseHoldRow(t, ds, child2),
			"resume authorization stops the lead restoring an otherwise eligible child: key, marker, saved state, state and timestamp stay unchanged")
		assert.Equal(t, child2InterventionsBefore, interventionActions(t, ds, admin, child2))
	})
}
