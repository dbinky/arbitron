package sqlite

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/notification"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type testDB struct {
	DB *sql.DB
}

func setupTestDB(t *testing.T) testDB {
	t.Helper()
	db, err := Open(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	err = RunMigrations(db)
	require.NoError(t, err)
	return testDB{DB: db}
}

// ---------------------------------------------------------------------------
// Migration tests
// ---------------------------------------------------------------------------

func TestRunMigrations_Up(t *testing.T) {
	db := setupTestDB(t)
	var count int
	require.NoError(t, db.DB.QueryRow("SELECT COUNT(*) FROM users").Scan(&count))
	assert.Equal(t, 1, count)
}

func TestRunMigrations_Idempotent(t *testing.T) {
	db := setupTestDB(t)
	err := RunMigrations(db.DB)
	require.NoError(t, err)
}

func TestRunMigrations_DefaultAdminSeeded(t *testing.T) {
	db := setupTestDB(t)
	var username, role string
	require.NoError(t, db.DB.QueryRow(
		"SELECT username, role FROM users WHERE username = 'local'").Scan(&username, &role))
	assert.Equal(t, "local", username)
	assert.Equal(t, "admin", role)
}

// ---------------------------------------------------------------------------
// UserRepo tests
// ---------------------------------------------------------------------------

func TestUserRepo_GetDefaultUser(t *testing.T) {
	db := setupTestDB(t)
	repo := NewUserRepo(db.DB)

	id, err := repo.GetDefaultUser(context.Background())
	require.NoError(t, err)
	assert.NotEqual(t, uuid.Nil, id)
}

// ---------------------------------------------------------------------------
// InstanceRepo tests
// ---------------------------------------------------------------------------

func newTestInstance(t *testing.T, ownerID uuid.UUID) *instance.Instance {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	return &instance.Instance{
		ID:                uuid.New(),
		OwnerID:           ownerID,
		WorkflowName:      "test-workflow",
		WorkflowSnapshot:  map[string]any{"name": "test-workflow"},
		State:             instance.StateRunning,
		Priority:          instance.PriorityNormal,
		Variables:         map[string]any{"key": "value"},
		OriginalVariables: map[string]any{"key": "value"},
		ModelPins:         map[string]string{},
		ModelPinsVersion:  instance.ModelPinsVersionSnapshot,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
}

func TestInstanceRepo_CreateAndGet(t *testing.T) {
	db := setupTestDB(t)
	userRepo := NewUserRepo(db.DB)
	repo := NewInstanceRepo(db.DB)

	ownerID, err := userRepo.GetDefaultUser(context.Background())
	require.NoError(t, err)

	inst := newTestInstance(t, ownerID)
	err = repo.Create(context.Background(), inst)
	require.NoError(t, err)

	got, err := repo.Get(context.Background(), inst.ID)
	require.NoError(t, err)
	assert.Equal(t, inst.ID, got.ID)
	assert.Equal(t, inst.WorkflowName, got.WorkflowName)
	assert.Equal(t, instance.StateRunning, got.State)
	assert.Equal(t, instance.PriorityNormal, got.Priority)
	assert.Equal(t, "value", got.Variables["key"])
	assert.Equal(t, "value", got.OriginalVariables["key"])
	assert.Nil(t, got.CurrentNodeID)
	assert.Nil(t, got.FailedNodeID)
}

func TestInstanceRepo_GetNotFound(t *testing.T) {
	db := setupTestDB(t)
	repo := NewInstanceRepo(db.DB)

	_, err := repo.Get(context.Background(), uuid.New())
	require.Error(t, err)
	assert.ErrorIs(t, err, instance.ErrNotFound)
}

func TestInstanceRepo_UpdateState(t *testing.T) {
	db := setupTestDB(t)
	userRepo := NewUserRepo(db.DB)
	repo := NewInstanceRepo(db.DB)

	ownerID, _ := userRepo.GetDefaultUser(context.Background())
	inst := newTestInstance(t, ownerID)
	require.NoError(t, repo.Create(context.Background(), inst))

	require.NoError(t, repo.UpdateState(context.Background(), inst.ID, instance.StatePaused))

	got, err := repo.Get(context.Background(), inst.ID)
	require.NoError(t, err)
	assert.Equal(t, instance.StatePaused, got.State)
}

func TestInstanceRepo_UpdateState_Cancelled(t *testing.T) {
	db := setupTestDB(t)
	userRepo := NewUserRepo(db.DB)
	repo := NewInstanceRepo(db.DB)

	ownerID, _ := userRepo.GetDefaultUser(context.Background())
	inst := newTestInstance(t, ownerID)
	require.NoError(t, repo.Create(context.Background(), inst))

	require.NoError(t, repo.UpdateState(context.Background(), inst.ID, instance.StateCancelled))

	got, err := repo.Get(context.Background(), inst.ID)
	require.NoError(t, err)
	assert.Equal(t, instance.StateCancelled, got.State)
}

func TestInstanceRepo_UpdateVariables(t *testing.T) {
	db := setupTestDB(t)
	userRepo := NewUserRepo(db.DB)
	repo := NewInstanceRepo(db.DB)

	ownerID, _ := userRepo.GetDefaultUser(context.Background())
	inst := newTestInstance(t, ownerID)
	require.NoError(t, repo.Create(context.Background(), inst))

	newVars := map[string]any{"key": "updated", "extra": float64(42)}
	require.NoError(t, repo.UpdateVariables(context.Background(), inst.ID, newVars))

	got, err := repo.Get(context.Background(), inst.ID)
	require.NoError(t, err)
	assert.Equal(t, "updated", got.Variables["key"])
	assert.Equal(t, float64(42), got.Variables["extra"])
}

func TestInstanceRepo_UpdateVariables_PreservesOriginalVariables(t *testing.T) {
	db := setupTestDB(t)
	userRepo := NewUserRepo(db.DB)
	repo := NewInstanceRepo(db.DB)

	ownerID, _ := userRepo.GetDefaultUser(context.Background())
	inst := newTestInstance(t, ownerID)
	inst.OriginalVariables = map[string]any{"original": "yes"}
	require.NoError(t, repo.Create(context.Background(), inst))

	require.NoError(t, repo.UpdateVariables(context.Background(), inst.ID, map[string]any{"key": "changed"}))

	got, err := repo.Get(context.Background(), inst.ID)
	require.NoError(t, err)
	assert.Equal(t, "changed", got.Variables["key"])
	assert.Equal(t, "yes", got.OriginalVariables["original"])
}

func TestInstanceRepo_UpdateCurrentNode(t *testing.T) {
	db := setupTestDB(t)
	userRepo := NewUserRepo(db.DB)
	repo := NewInstanceRepo(db.DB)

	ownerID, _ := userRepo.GetDefaultUser(context.Background())
	inst := newTestInstance(t, ownerID)
	require.NoError(t, repo.Create(context.Background(), inst))

	require.NoError(t, repo.UpdateCurrentNode(context.Background(), inst.ID, "node-b"))

	got, err := repo.Get(context.Background(), inst.ID)
	require.NoError(t, err)
	require.NotNil(t, got.CurrentNodeID)
	assert.Equal(t, "node-b", *got.CurrentNodeID)
}

func TestInstanceRepo_SetFailed(t *testing.T) {
	db := setupTestDB(t)
	userRepo := NewUserRepo(db.DB)
	repo := NewInstanceRepo(db.DB)

	ownerID, _ := userRepo.GetDefaultUser(context.Background())
	inst := newTestInstance(t, ownerID)
	require.NoError(t, repo.Create(context.Background(), inst))

	require.NoError(t, repo.SetFailed(context.Background(), inst.ID, "node-b"))

	got, err := repo.Get(context.Background(), inst.ID)
	require.NoError(t, err)
	assert.Equal(t, instance.StateFailed, got.State)
	require.NotNil(t, got.FailedNodeID)
	assert.Equal(t, "node-b", *got.FailedNodeID)
	assert.NotNil(t, got.CompletedAt)
}

// FailExpiredWebhookWait is the ONE guarded write the webhook expiry path uses.
// Its predicate — the row is still `waiting` AND its webhook_token still equals
// the token the caller read from its instance snapshot (a live callback's read,
// or a recovery listing) — is what protects a delivery or a retry that committed
// after that read, so the write itself must carry the guard and the unbind, not
// a second read and a follow-up UPDATE.
func TestInstanceRepo_FailExpiredWebhookWait(t *testing.T) {
	ctx := context.Background()
	db := setupTestDB(t)
	repo := NewInstanceRepo(db.DB)

	ownerID, err := NewUserRepo(db.DB).GetDefaultUser(ctx)
	require.NoError(t, err)

	// armWebhook puts an instance into a webhook wait bound to token/hash and
	// seeds all three webhook columns, including the receipt. Tokens are unique
	// per row (idx_instances_webhook_token), so each subtest uses its own.
	armWebhook := func(t *testing.T, instances *InstanceRepo, id uuid.UUID, token, hash string) {
		t.Helper()
		require.NoError(t, instances.UpdateState(ctx, id, instance.StateWaiting))
		require.NoError(t, instances.SetWebhookFields(ctx, id, &token, &hash))
		require.NoError(t, instances.SetWebhookReceived(ctx, id, time.Now()))
	}

	t.Run("a waiting wait fails and unbinds", func(t *testing.T) {
		inst := newTestInstance(t, ownerID)
		require.NoError(t, repo.Create(ctx, inst))
		armWebhook(t, repo, inst.ID, "tok-wait", "hash-wait")

		ok, err := repo.FailExpiredWebhookWait(ctx, inst.ID, "tok-wait", "node-wait")
		require.NoError(t, err)
		assert.True(t, ok)

		got, err := repo.Get(ctx, inst.ID)
		require.NoError(t, err)
		assert.Equal(t, instance.StateFailed, got.State)
		require.NotNil(t, got.FailedNodeID)
		assert.Equal(t, "node-wait", *got.FailedNodeID)
		assert.NotNil(t, got.CompletedAt)
		assert.Nil(t, got.WebhookToken)
		assert.Nil(t, got.WebhookSecretHash)
		assert.Nil(t, got.WebhookReceivedAt)
	})

	t.Run("a running row keeps its binding", func(t *testing.T) {
		inst := newTestInstance(t, ownerID) // created running
		require.NoError(t, repo.Create(ctx, inst))
		require.NoError(t, repo.SetWebhookFields(ctx, inst.ID, ptr("tok-run"), ptr("hash-run")))
		require.NoError(t, repo.SetWebhookReceived(ctx, inst.ID, time.Now()))
		before, err := repo.Get(ctx, inst.ID)
		require.NoError(t, err)

		ok, err := repo.FailExpiredWebhookWait(ctx, inst.ID, "tok-run", "node-wait")
		require.NoError(t, err)
		assert.False(t, ok)

		got, err := repo.Get(ctx, inst.ID)
		require.NoError(t, err)
		assert.Equal(t, before, got, "a delivery that already restarted the run must not be overwritten")
		require.NotNil(t, got.WebhookToken)
		assert.Equal(t, "tok-run", *got.WebhookToken)
		require.NotNil(t, got.WebhookSecretHash)
		assert.Equal(t, "hash-run", *got.WebhookSecretHash)
		assert.NotNil(t, got.WebhookReceivedAt)
	})

	t.Run("a newer wait keeps its token", func(t *testing.T) {
		inst := newTestInstance(t, ownerID)
		require.NoError(t, repo.Create(ctx, inst))
		armWebhook(t, repo, inst.ID, "tok-new2", "hash-new2")
		before, err := repo.Get(ctx, inst.ID)
		require.NoError(t, err)

		ok, err := repo.FailExpiredWebhookWait(ctx, inst.ID, "tok-stale", "node-wait")
		require.NoError(t, err)
		assert.False(t, ok)

		got, err := repo.Get(ctx, inst.ID)
		require.NoError(t, err)
		assert.Equal(t, before, got, "an expiry armed for T must not fail a wait re-armed with T2")
		require.NotNil(t, got.WebhookToken)
		assert.Equal(t, "tok-new2", *got.WebhookToken)
	})

	t.Run("a group-task child gets the SetFailed receipt", func(t *testing.T) {
		groups, instances, run := terminalRun(t, db.DB, "a", "b")
		viaSetFailed, viaGuarded := run.Tasks[0].ChildInstanceID, run.Tasks[1].ChildInstanceID
		vars := map[string]any{"value": "same"}
		require.NoError(t, instances.UpdateVariables(ctx, viaSetFailed, vars))
		require.NoError(t, instances.UpdateVariables(ctx, viaGuarded, vars))
		require.NoError(t, instances.SetFailed(ctx, viaSetFailed, "g"))
		armWebhook(t, instances, viaGuarded, "tok-child", "hash-child")

		ok, err := instances.FailExpiredWebhookWait(ctx, viaGuarded, "tok-child", "g")
		require.NoError(t, err)
		require.True(t, ok)

		roster := terminalRoster(t, groups, run.ID)
		require.NotNil(t, roster.Tasks[0].TerminalSeq)
		require.NotNil(t, roster.Tasks[1].TerminalSeq, "the guarded write must ride the same 019 receipt trigger as SetFailed")
		assert.Equal(t, roster.Tasks[0].Failure, roster.Tasks[1].Failure)
		assert.Equal(t, roster.Tasks[0].Result, roster.Tasks[1].Result)
		assert.Equal(t, "failed", roster.Tasks[1].Failure["state"])
		assert.Equal(t, "g", roster.Tasks[1].Failure["failedNodeId"])
	})

	t.Run("one statement: the fail and the unbind land together", func(t *testing.T) {
		inst := newTestInstance(t, ownerID)
		require.NoError(t, repo.Create(ctx, inst))
		armWebhook(t, repo, inst.ID, "tok-atomic", "hash-atomic")

		// A test-local AFTER UPDATE trigger records what each update of the row
		// left behind. Two statements (a clear, then a fail) would log two rows,
		// and the first would still carry the binding.
		_, err := db.DB.Exec(`CREATE TABLE expiry_update_log (
			instance_id TEXT, state TEXT,
			webhook_token TEXT, webhook_secret_hash TEXT, webhook_received_at TEXT)`)
		require.NoError(t, err)
		_, err = db.DB.Exec(`CREATE TRIGGER expiry_update_logger AFTER UPDATE ON instances
		BEGIN
			INSERT INTO expiry_update_log (instance_id, state, webhook_token, webhook_secret_hash, webhook_received_at)
			VALUES (NEW.id, NEW.state, NEW.webhook_token, NEW.webhook_secret_hash, NEW.webhook_received_at);
		END`)
		require.NoError(t, err)

		ok, err := repo.FailExpiredWebhookWait(ctx, inst.ID, "tok-atomic", "node-wait")
		require.NoError(t, err)
		require.True(t, ok)

		rows, err := db.DB.Query(`SELECT state, webhook_token, webhook_secret_hash, webhook_received_at
			FROM expiry_update_log WHERE instance_id = ?`, inst.ID.String())
		require.NoError(t, err)
		defer rows.Close()
		updates := 0
		for rows.Next() {
			updates++
			var state string
			var token, hash, received sql.NullString
			require.NoError(t, rows.Scan(&state, &token, &hash, &received))
			assert.Equal(t, "failed", state, "the state must already be failed in the same statement")
			assert.False(t, token.Valid, "the token must already be NULL in the same statement")
			assert.False(t, hash.Valid, "the secret hash must already be NULL in the same statement")
			assert.False(t, received.Valid, "the receipt must already be NULL in the same statement")
		}
		require.NoError(t, rows.Err())
		assert.Equal(t, 1, updates, "the expiry must be exactly one update of the row")
	})

	t.Run("an unknown instance matches no row", func(t *testing.T) {
		ok, err := repo.FailExpiredWebhookWait(ctx, uuid.New(), "tok-unknown", "node-unknown")
		require.NoError(t, err)
		assert.False(t, ok, "an expiry for a missing row reports that it wrote nothing")
	})

	t.Run("a tokenless wait is not failed by a token", func(t *testing.T) {
		inst := newTestInstance(t, ownerID)
		require.NoError(t, repo.Create(ctx, inst))
		require.NoError(t, repo.UpdateState(ctx, inst.ID, instance.StateWaiting))
		before, err := repo.Get(ctx, inst.ID)
		require.NoError(t, err)

		ok, err := repo.FailExpiredWebhookWait(ctx, inst.ID, "tok-any", "node-wait")
		require.NoError(t, err)
		assert.False(t, ok, "a wait with no token must not match a non-empty token")

		got, err := repo.Get(ctx, inst.ID)
		require.NoError(t, err)
		assert.Equal(t, before, got)
		assert.Nil(t, got.WebhookToken)
	})

	t.Run("an empty token does not match a bound wait", func(t *testing.T) {
		inst := newTestInstance(t, ownerID)
		require.NoError(t, repo.Create(ctx, inst))
		armWebhook(t, repo, inst.ID, "tok-empty-guard", "hash-empty-guard")
		before, err := repo.Get(ctx, inst.ID)
		require.NoError(t, err)

		ok, err := repo.FailExpiredWebhookWait(ctx, inst.ID, "", "node-wait")
		require.NoError(t, err)
		assert.False(t, ok, "an empty token must not match a wait bound to a real token")

		got, err := repo.Get(ctx, inst.ID)
		require.NoError(t, err)
		assert.Equal(t, before, got)
		require.NotNil(t, got.WebhookToken)
		assert.Equal(t, "tok-empty-guard", *got.WebhookToken)
	})

	t.Run("a second expiry does not rewrite a failed row", func(t *testing.T) {
		inst := newTestInstance(t, ownerID)
		require.NoError(t, repo.Create(ctx, inst))
		armWebhook(t, repo, inst.ID, "tok-repeat", "hash-repeat")

		ok, err := repo.FailExpiredWebhookWait(ctx, inst.ID, "tok-repeat", "node-first")
		require.NoError(t, err)
		require.True(t, ok)
		afterFirst, err := repo.Get(ctx, inst.ID)
		require.NoError(t, err)

		ok, err = repo.FailExpiredWebhookWait(ctx, inst.ID, "tok-repeat", "node-second")
		require.NoError(t, err)
		assert.False(t, ok, "a row that is already failed no longer matches the waiting guard")

		got, err := repo.Get(ctx, inst.ID)
		require.NoError(t, err)
		assert.Equal(t, afterFirst, got, "a duplicate expiry must not rewrite completed_at or failed_node_id")
		require.NotNil(t, got.FailedNodeID)
		assert.Equal(t, "node-first", *got.FailedNodeID)
	})
}

func TestInstanceRepo_SetCompleted(t *testing.T) {
	db := setupTestDB(t)
	userRepo := NewUserRepo(db.DB)
	repo := NewInstanceRepo(db.DB)

	ownerID, _ := userRepo.GetDefaultUser(context.Background())
	inst := newTestInstance(t, ownerID)
	require.NoError(t, repo.Create(context.Background(), inst))

	require.NoError(t, repo.SetCompleted(context.Background(), inst.ID))

	got, err := repo.Get(context.Background(), inst.ID)
	require.NoError(t, err)
	assert.Equal(t, instance.StateCompleted, got.State)
	assert.NotNil(t, got.CompletedAt)
}

func TestInstanceRepo_List(t *testing.T) {
	db := setupTestDB(t)
	userRepo := NewUserRepo(db.DB)
	repo := NewInstanceRepo(db.DB)

	ownerID, _ := userRepo.GetDefaultUser(context.Background())

	inst1 := newTestInstance(t, ownerID)
	inst2 := newTestInstance(t, ownerID)
	require.NoError(t, repo.Create(context.Background(), inst1))
	require.NoError(t, repo.Create(context.Background(), inst2))
	require.NoError(t, repo.UpdateState(context.Background(), inst2.ID, instance.StateCompleted))

	all, err := repo.List(context.Background(), instance.ListFilters{Unconstrained: true, Limit: 100})
	require.NoError(t, err)
	assert.GreaterOrEqual(t, len(all), 2)

	running := instance.StateRunning
	filtered, err := repo.List(context.Background(), instance.ListFilters{Unconstrained: true, State: &running, Limit: 100})
	require.NoError(t, err)
	for _, s := range filtered {
		assert.Equal(t, instance.StateRunning, s.State)
	}

	wfName := "test-workflow"
	byName, err := repo.List(context.Background(), instance.ListFilters{Unconstrained: true, WorkflowName: &wfName, Limit: 100})
	require.NoError(t, err)
	for _, s := range byName {
		assert.Equal(t, "test-workflow", s.WorkflowName)
	}
}

func TestInstanceRepo_List_OwnerFilter(t *testing.T) {
	db := setupTestDB(t)
	userRepo := NewUserRepo(db.DB)
	repo := NewInstanceRepo(db.DB)
	ctx := context.Background()

	ownerA, err := userRepo.GetDefaultUser(ctx)
	require.NoError(t, err)

	ownerB := uuid.New()
	subjectB := "owner-b-subject"
	require.NoError(t, userRepo.Create(ctx, &instance.User{
		ID:       ownerB,
		Subject:  &subjectB,
		Username: "owner-b",
		Role:     "user",
	}))

	instA := newTestInstance(t, ownerA)
	instB := newTestInstance(t, ownerB)
	require.NoError(t, repo.Create(ctx, instA))
	require.NoError(t, repo.Create(ctx, instB))

	// OwnerID = ownerA -> only ownerA's row.
	scoped, err := repo.List(ctx, instance.ListFilters{OwnerID: &ownerA, Limit: 100})
	require.NoError(t, err)
	ids := summaryIDs(scoped)
	assert.Contains(t, ids, instA.ID)
	assert.NotContains(t, ids, instB.ID, "owner filter must hide another owner's instances")

	// OwnerID = nil -> both rows (admin/unconstrained).
	all, err := repo.List(ctx, instance.ListFilters{Unconstrained: true, Limit: 100})
	require.NoError(t, err)
	allIDs := summaryIDs(all)
	assert.Contains(t, allIDs, instA.ID)
	assert.Contains(t, allIDs, instB.ID)
}

func summaryIDs(s []instance.InstanceSummary) []uuid.UUID {
	ids := make([]uuid.UUID, len(s))
	for i, x := range s {
		ids[i] = x.ID
	}
	return ids
}

// ---------------------------------------------------------------------------
// InterventionRepo + migration 007 tests
// ---------------------------------------------------------------------------

func TestMigration007_InterventionsTableExists(t *testing.T) {
	db := setupTestDB(t)
	var name string
	require.NoError(t, db.DB.QueryRow(
		"SELECT name FROM sqlite_master WHERE type='table' AND name='instance_interventions'").Scan(&name))
	assert.Equal(t, "instance_interventions", name)

	var idx string
	require.NoError(t, db.DB.QueryRow(
		"SELECT name FROM sqlite_master WHERE type='index' AND name='idx_instance_interventions_instance'").Scan(&idx))
	assert.Equal(t, "idx_instance_interventions_instance", idx)
}

// TestMigration016_WorkflowIdentitySchemaExists verifies that migration 016
// creates the workflow_identity table and its index, and that the UNIQUE(name)
// constraint — which is the authoritative global-uniqueness rule per the spec —
// is enforced at the database level.
func TestMigration016_WorkflowIdentitySchemaExists(t *testing.T) {
	db := setupTestDB(t)

	// Table must exist.
	var tblName string
	require.NoError(t, db.DB.QueryRow(
		"SELECT name FROM sqlite_master WHERE type='table' AND name='workflow_identity'").Scan(&tblName))
	assert.Equal(t, "workflow_identity", tblName)

	// Owner index must exist.
	var idxName string
	require.NoError(t, db.DB.QueryRow(
		"SELECT name FROM sqlite_master WHERE type='index' AND name='idx_workflow_identity_owner'").Scan(&idxName))
	assert.Equal(t, "idx_workflow_identity_owner", idxName)

	// UNIQUE(name) is the authoritative global-uniqueness rule: verify it is
	// enforced at the SQL level, not only by application code.
	id1 := uuid.New().String()
	id2 := uuid.New().String()
	_, err := db.DB.Exec(
		`INSERT INTO workflow_identity (id, name, scope) VALUES (?, ?, 'private')`,
		id1, "collision-test")
	require.NoError(t, err)

	_, err = db.DB.Exec(
		`INSERT INTO workflow_identity (id, name, scope) VALUES (?, ?, 'shared')`,
		id2, "collision-test")
	require.Error(t, err, "UNIQUE(name) must prevent a second row with the same name")
	assert.Contains(t, err.Error(), "UNIQUE constraint failed",
		"SQLite must surface the constraint name in the error message")
}

func TestInterventionRepo_CreateAndList(t *testing.T) {
	db := setupTestDB(t)
	userRepo := NewUserRepo(db.DB)
	instRepo := NewInstanceRepo(db.DB)
	ivRepo := NewInterventionRepo(db.DB)
	ctx := context.Background()

	owner, err := userRepo.GetDefaultUser(ctx)
	require.NoError(t, err)
	inst := newTestInstance(t, owner)
	require.NoError(t, instRepo.Create(ctx, inst))

	actor := uuid.New()
	detail := "high"
	require.NoError(t, ivRepo.Create(ctx, &instance.Intervention{
		ID:          uuid.New(),
		InstanceID:  inst.ID,
		ActorUserID: actor,
		Action:      instance.ActionSetPriority,
		Detail:      &detail,
	}))
	// A second row with a nil detail.
	require.NoError(t, ivRepo.Create(ctx, &instance.Intervention{
		ID:          uuid.New(),
		InstanceID:  inst.ID,
		ActorUserID: actor,
		Action:      instance.ActionPause,
		Detail:      nil,
	}))

	rows, err := ivRepo.ListByInstance(ctx, inst.ID)
	require.NoError(t, err)
	require.Len(t, rows, 2)

	// Ordered by created_at ASC; both share the actor and instance.
	assert.Equal(t, actor, rows[0].ActorUserID)
	assert.Equal(t, inst.ID, rows[0].InstanceID)

	var sawSetPriority, sawPause bool
	for _, r := range rows {
		switch r.Action {
		case instance.ActionSetPriority:
			sawSetPriority = true
			require.NotNil(t, r.Detail)
			assert.Equal(t, "high", *r.Detail)
		case instance.ActionPause:
			sawPause = true
			assert.Nil(t, r.Detail, "nullable detail is preserved as nil")
		}
	}
	assert.True(t, sawSetPriority)
	assert.True(t, sawPause)

	// A different instance has none.
	none, err := ivRepo.ListByInstance(ctx, uuid.New())
	require.NoError(t, err)
	assert.Empty(t, none)
}

func TestInstanceRepo_ListRunning(t *testing.T) {
	db := setupTestDB(t)
	userRepo := NewUserRepo(db.DB)
	repo := NewInstanceRepo(db.DB)

	ownerID, _ := userRepo.GetDefaultUser(context.Background())

	inst := newTestInstance(t, ownerID)
	require.NoError(t, repo.Create(context.Background(), inst))

	running, err := repo.ListRunning(context.Background())
	require.NoError(t, err)

	ids := make([]uuid.UUID, len(running))
	for i, r := range running {
		ids[i] = r.ID
	}
	assert.Contains(t, ids, inst.ID)
}

// ---------------------------------------------------------------------------
// NodeExecutionRepo tests
// ---------------------------------------------------------------------------

func TestNodeExecutionRepo_CreateAndListByInstance(t *testing.T) {
	db := setupTestDB(t)
	userRepo := NewUserRepo(db.DB)
	instRepo := NewInstanceRepo(db.DB)
	repo := NewNodeExecutionRepo(db.DB)

	ownerID, _ := userRepo.GetDefaultUser(context.Background())
	inst := newTestInstance(t, ownerID)
	require.NoError(t, instRepo.Create(context.Background(), inst))

	now := time.Now().UTC().Truncate(time.Second)
	exec := &instance.NodeExecution{
		ID:         uuid.New(),
		InstanceID: inst.ID,
		NodeID:     "node-a",
		Attempt:    1,
		Status:     instance.NodeStatusSucceeded,
		StartedAt:  now,
	}
	require.NoError(t, repo.Create(context.Background(), exec))

	executions, err := repo.ListByInstance(context.Background(), inst.ID)
	require.NoError(t, err)
	require.Len(t, executions, 1)
	assert.Equal(t, exec.ID, executions[0].ID)
	assert.Equal(t, "node-a", executions[0].NodeID)
	assert.Equal(t, instance.NodeStatusSucceeded, executions[0].Status)
}

func TestNodeExecutionRepo_Update(t *testing.T) {
	db := setupTestDB(t)
	userRepo := NewUserRepo(db.DB)
	instRepo := NewInstanceRepo(db.DB)
	repo := NewNodeExecutionRepo(db.DB)

	ownerID, _ := userRepo.GetDefaultUser(context.Background())
	inst := newTestInstance(t, ownerID)
	require.NoError(t, instRepo.Create(context.Background(), inst))

	now := time.Now().UTC().Truncate(time.Second)
	exec := &instance.NodeExecution{
		ID:         uuid.New(),
		InstanceID: inst.ID,
		NodeID:     "node-a",
		Attempt:    1,
		Status:     instance.NodeStatusFailed,
		StartedAt:  now,
	}
	require.NoError(t, repo.Create(context.Background(), exec))

	exec.Status = instance.NodeStatusSkipped
	require.NoError(t, repo.Update(context.Background(), exec))

	executions, err := repo.ListByInstance(context.Background(), inst.ID)
	require.NoError(t, err)
	require.Len(t, executions, 1)
	assert.Equal(t, instance.NodeStatusSkipped, executions[0].Status)
}

func TestNodeExecutionRepo_FullyPopulated(t *testing.T) {
	db := setupTestDB(t)
	userRepo := NewUserRepo(db.DB)
	instRepo := NewInstanceRepo(db.DB)
	repo := NewNodeExecutionRepo(db.DB)

	ownerID, _ := userRepo.GetDefaultUser(context.Background())
	inst := newTestInstance(t, ownerID)
	require.NoError(t, instRepo.Create(context.Background(), inst))

	model := "claude-sonnet-4-6"
	tokensIn := 512
	tokensOut := 256
	stdout := "hello\n"
	stderr := "warn\n"
	exitCode := 0
	now := time.Now().UTC().Truncate(time.Second)
	completed := now.Add(time.Second)

	exec := &instance.NodeExecution{
		ID:             uuid.New(),
		InstanceID:     inst.ID,
		NodeID:         "node-llm",
		Attempt:        1,
		Status:         instance.NodeStatusSucceeded,
		ResolvedInputs: map[string]any{"prompt": "hello"},
		Output:         map[string]any{"result": "world"},
		LLMModel:       &model,
		LLMTokensIn:    &tokensIn,
		LLMTokensOut:   &tokensOut,
		ScriptStdout:   &stdout,
		ScriptStderr:   &stderr,
		ScriptExitCode: &exitCode,
		StartedAt:      now,
		CompletedAt:    &completed,
	}
	require.NoError(t, repo.Create(context.Background(), exec))

	execs, err := repo.ListByInstance(context.Background(), inst.ID)
	require.NoError(t, err)
	require.Len(t, execs, 1)
	got := execs[0]

	assert.Equal(t, "hello", got.ResolvedInputs["prompt"])
	assert.Equal(t, "world", got.Output["result"])
	require.NotNil(t, got.LLMModel)
	assert.Equal(t, model, *got.LLMModel)
	require.NotNil(t, got.LLMTokensIn)
	assert.Equal(t, tokensIn, *got.LLMTokensIn)
	require.NotNil(t, got.LLMTokensOut)
	assert.Equal(t, tokensOut, *got.LLMTokensOut)
	require.NotNil(t, got.ScriptStdout)
	assert.Equal(t, stdout, *got.ScriptStdout)
	require.NotNil(t, got.ScriptStderr)
	assert.Equal(t, stderr, *got.ScriptStderr)
	require.NotNil(t, got.ScriptExitCode)
	assert.Equal(t, exitCode, *got.ScriptExitCode)
	require.NotNil(t, got.CompletedAt)
}

func TestNodeExecutionRepo_GetByInstanceAndNode_MultipleAttempts(t *testing.T) {
	db := setupTestDB(t)
	userRepo := NewUserRepo(db.DB)
	instRepo := NewInstanceRepo(db.DB)
	repo := NewNodeExecutionRepo(db.DB)

	ownerID, _ := userRepo.GetDefaultUser(context.Background())
	inst := newTestInstance(t, ownerID)
	require.NoError(t, instRepo.Create(context.Background(), inst))

	now := time.Now().UTC().Truncate(time.Second)

	exec1 := &instance.NodeExecution{
		ID: uuid.New(), InstanceID: inst.ID, NodeID: "node-a",
		Attempt: 1, Status: instance.NodeStatusFailed, StartedAt: now,
	}
	exec2 := &instance.NodeExecution{
		ID: uuid.New(), InstanceID: inst.ID, NodeID: "node-a",
		Attempt: 2, Status: instance.NodeStatusSucceeded, StartedAt: now.Add(time.Second),
	}
	require.NoError(t, repo.Create(context.Background(), exec1))
	require.NoError(t, repo.Create(context.Background(), exec2))

	got, err := repo.GetByInstanceAndNode(context.Background(), inst.ID, "node-a")
	require.NoError(t, err)
	assert.Equal(t, 2, got.Attempt)
	assert.Equal(t, instance.NodeStatusSucceeded, got.Status)
}

func TestNodeExecutionRepo_GetByInstanceAndNode_NotFound(t *testing.T) {
	db := setupTestDB(t)
	userRepo := NewUserRepo(db.DB)
	instRepo := NewInstanceRepo(db.DB)
	repo := NewNodeExecutionRepo(db.DB)

	ownerID, _ := userRepo.GetDefaultUser(context.Background())
	inst := newTestInstance(t, ownerID)
	require.NoError(t, instRepo.Create(context.Background(), inst))

	_, err := repo.GetByInstanceAndNode(context.Background(), inst.ID, "nonexistent-node")
	require.Error(t, err)
	assert.ErrorIs(t, err, instance.ErrNotFound)
}

// ---------------------------------------------------------------------------
// VariableSnapshotRepo tests
// ---------------------------------------------------------------------------

func TestVariableSnapshotRepo_CreateAndListByInstance(t *testing.T) {
	db := setupTestDB(t)
	userRepo := NewUserRepo(db.DB)
	instRepo := NewInstanceRepo(db.DB)
	repo := NewVariableSnapshotRepo(db.DB)

	ownerID, _ := userRepo.GetDefaultUser(context.Background())
	inst := newTestInstance(t, ownerID)
	require.NoError(t, instRepo.Create(context.Background(), inst))

	snap := &instance.VariableSnapshot{
		ID:         uuid.New(),
		InstanceID: inst.ID,
		NodeID:     "node-a",
		Variables:  map[string]any{"result": "ok"},
		CapturedAt: time.Now().UTC().Truncate(time.Second),
	}
	require.NoError(t, repo.Create(context.Background(), snap))

	snaps, err := repo.ListByInstance(context.Background(), inst.ID)
	require.NoError(t, err)
	require.Len(t, snaps, 1)
	assert.Equal(t, snap.ID, snaps[0].ID)
	assert.Equal(t, "node-a", snaps[0].NodeID)
	assert.Equal(t, "ok", snaps[0].Variables["result"])
}

// ---------------------------------------------------------------------------
// NotificationRepo tests
// ---------------------------------------------------------------------------

func TestNotificationRepo_CreateAndList(t *testing.T) {
	db := setupTestDB(t)
	userRepo := NewUserRepo(db.DB)
	instRepo := NewInstanceRepo(db.DB)
	repo := NewNotificationRepo(db.DB)

	ownerID, _ := userRepo.GetDefaultUser(context.Background())
	inst := newTestInstance(t, ownerID)
	require.NoError(t, instRepo.Create(context.Background(), inst))

	n := &notification.Notification{
		ID:         uuid.New(),
		InstanceID: inst.ID,
		Type:       notification.TypeFailed,
	}
	require.NoError(t, repo.Create(context.Background(), n))

	list, err := repo.List(context.Background(), notification.ListFilters{Limit: 10})
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, n.ID, list[0].ID)
	assert.Equal(t, notification.TypeFailed, list[0].Type)
	assert.False(t, list[0].Read)
	assert.False(t, list[0].Dismissed)
}

func TestNotificationRepo_CountUnread(t *testing.T) {
	db := setupTestDB(t)
	userRepo := NewUserRepo(db.DB)
	instRepo := NewInstanceRepo(db.DB)
	repo := NewNotificationRepo(db.DB)

	ownerID, _ := userRepo.GetDefaultUser(context.Background())
	inst := newTestInstance(t, ownerID)
	require.NoError(t, instRepo.Create(context.Background(), inst))

	n := &notification.Notification{
		ID:         uuid.New(),
		InstanceID: inst.ID,
		Type:       notification.TypeCompleted,
	}
	require.NoError(t, repo.Create(context.Background(), n))

	count, err := repo.CountUnread(context.Background(), nil)
	require.NoError(t, err)
	assert.Equal(t, 1, count)

	require.NoError(t, repo.MarkAllRead(context.Background(), nil))
	count, err = repo.CountUnread(context.Background(), nil)
	require.NoError(t, err)
	assert.Equal(t, 0, count)
}

func TestNotificationRepo_Dismiss(t *testing.T) {
	db := setupTestDB(t)
	userRepo := NewUserRepo(db.DB)
	instRepo := NewInstanceRepo(db.DB)
	repo := NewNotificationRepo(db.DB)

	ownerID, _ := userRepo.GetDefaultUser(context.Background())
	inst := newTestInstance(t, ownerID)
	require.NoError(t, instRepo.Create(context.Background(), inst))

	n := &notification.Notification{
		ID:         uuid.New(),
		InstanceID: inst.ID,
		Type:       notification.TypeNeedsInteraction,
	}
	require.NoError(t, repo.Create(context.Background(), n))

	require.NoError(t, repo.Dismiss(context.Background(), n.ID, nil))

	dismissed := true
	list, err := repo.List(context.Background(), notification.ListFilters{Dismissed: &dismissed, Limit: 10})
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.True(t, list[0].Dismissed)
}

func TestNotificationRepo_Dismiss_NotFound(t *testing.T) {
	db := setupTestDB(t)
	repo := NewNotificationRepo(db.DB)

	err := repo.Dismiss(context.Background(), uuid.New(), nil)
	assert.ErrorIs(t, err, notification.ErrNotFound)
}

func TestNotificationRepo_IsolationByOwner(t *testing.T) {
	// Two users each have a notification. Verify every method returns only
	// the caller's own records when ownerID is set (non-admin), and all
	// records when ownerID is nil (admin).

	db := setupTestDB(t)
	userRepo := NewUserRepo(db.DB)
	instRepo := NewInstanceRepo(db.DB)
	notifRepo := NewNotificationRepo(db.DB)

	// Create two distinct users.
	user1 := &instance.User{ID: uuid.New(), Username: "alice", Role: "user"}
	user2 := &instance.User{ID: uuid.New(), Username: "bob", Role: "user"}
	require.NoError(t, userRepo.Create(context.Background(), user1))
	require.NoError(t, userRepo.Create(context.Background(), user2))

	// Each user owns one instance.
	inst1 := newTestInstance(t, user1.ID)
	inst2 := newTestInstance(t, user2.ID)
	require.NoError(t, instRepo.Create(context.Background(), inst1))
	require.NoError(t, instRepo.Create(context.Background(), inst2))

	// One notification per instance (per user).
	n1 := &notification.Notification{ID: uuid.New(), InstanceID: inst1.ID, Type: notification.TypeCompleted}
	n2 := &notification.Notification{ID: uuid.New(), InstanceID: inst2.ID, Type: notification.TypeFailed}
	require.NoError(t, notifRepo.Create(context.Background(), n1))
	require.NoError(t, notifRepo.Create(context.Background(), n2))

	t.Run("List with ownerID returns only that user's notifications", func(t *testing.T) {
		list, err := notifRepo.List(context.Background(), notification.ListFilters{OwnerID: &user1.ID, Limit: 10})
		require.NoError(t, err)
		require.Len(t, list, 1)
		assert.Equal(t, n1.ID, list[0].ID)
	})

	t.Run("List with nil ownerID (admin) returns all notifications", func(t *testing.T) {
		list, err := notifRepo.List(context.Background(), notification.ListFilters{Limit: 10})
		require.NoError(t, err)
		assert.Len(t, list, 2)
	})

	t.Run("CountUnread with ownerID counts only that user's unread", func(t *testing.T) {
		count, err := notifRepo.CountUnread(context.Background(), &user1.ID)
		require.NoError(t, err)
		assert.Equal(t, 1, count)

		count, err = notifRepo.CountUnread(context.Background(), &user2.ID)
		require.NoError(t, err)
		assert.Equal(t, 1, count)
	})

	t.Run("CountUnread with nil ownerID counts all unread", func(t *testing.T) {
		count, err := notifRepo.CountUnread(context.Background(), nil)
		require.NoError(t, err)
		assert.Equal(t, 2, count)
	})

	t.Run("MarkAllRead with ownerID marks only that user's notifications read", func(t *testing.T) {
		require.NoError(t, notifRepo.MarkAllRead(context.Background(), &user1.ID))

		count1, err := notifRepo.CountUnread(context.Background(), &user1.ID)
		require.NoError(t, err)
		assert.Equal(t, 0, count1)

		count2, err := notifRepo.CountUnread(context.Background(), &user2.ID)
		require.NoError(t, err)
		assert.Equal(t, 1, count2, "user2's notification must remain unread")
	})

	t.Run("Dismiss by another user's ownerID returns ErrNotFound", func(t *testing.T) {
		// user2 trying to dismiss user1's notification must fail.
		err := notifRepo.Dismiss(context.Background(), n1.ID, &user2.ID)
		assert.ErrorIs(t, err, notification.ErrNotFound, "cross-user dismiss must fail closed")
	})

	t.Run("Dismiss with nil ownerID (admin) can dismiss any notification", func(t *testing.T) {
		err := notifRepo.Dismiss(context.Background(), n2.ID, nil)
		assert.NoError(t, err)
	})
}

// ---------------------------------------------------------------------------
// QueueRepo tests
// ---------------------------------------------------------------------------

func TestQueueRepo_CountRunning(t *testing.T) {
	db := setupTestDB(t)
	userRepo := NewUserRepo(db.DB)
	instRepo := NewInstanceRepo(db.DB)
	queueRepo := NewQueueRepo(db.DB)

	ownerID, _ := userRepo.GetDefaultUser(context.Background())
	inst := newTestInstance(t, ownerID)
	require.NoError(t, instRepo.Create(context.Background(), inst))

	count, err := queueRepo.CountRunning(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, count)
}

func TestQueueRepo_NextEligible(t *testing.T) {
	db := setupTestDB(t)
	userRepo := NewUserRepo(db.DB)
	instRepo := NewInstanceRepo(db.DB)
	queueRepo := NewQueueRepo(db.DB)

	ownerID, _ := userRepo.GetDefaultUser(context.Background())

	inst := newTestInstance(t, ownerID)
	inst.State = instance.StateQueued
	now := time.Now().UTC().Truncate(time.Second)
	inst.QueuedAt = &now
	require.NoError(t, instRepo.Create(context.Background(), inst))

	eligible, err := queueRepo.NextEligible(context.Background(), 10, 5)
	require.NoError(t, err)
	require.NotNil(t, eligible)
	assert.Equal(t, inst.ID, eligible.ID)
}

func TestQueueRepo_NextEligible_RespectsGlobalCap(t *testing.T) {
	db := setupTestDB(t)
	userRepo := NewUserRepo(db.DB)
	instRepo := NewInstanceRepo(db.DB)
	queueRepo := NewQueueRepo(db.DB)

	ownerID, _ := userRepo.GetDefaultUser(context.Background())

	running := newTestInstance(t, ownerID)
	running.State = instance.StateRunning
	require.NoError(t, instRepo.Create(context.Background(), running))

	queued := newTestInstance(t, ownerID)
	queued.State = instance.StateQueued
	now := time.Now().UTC().Truncate(time.Second)
	queued.QueuedAt = &now
	require.NoError(t, instRepo.Create(context.Background(), queued))

	eligible, err := queueRepo.NextEligible(context.Background(), 1, 0)
	require.NoError(t, err)
	assert.Nil(t, eligible)
}
