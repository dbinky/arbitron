package sqlite

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/config"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/queue"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The webhook expiry path is proved through the real SQLite repositories and
// the real queue Manager, wired the way cmd/arbitron wires them. The wrappers
// below only commit the competing writes a delivery or a retry would make
// between the Manager's read and its guarded write.

type expiryStarter struct{}

func (expiryStarter) StartInstance(context.Context, uuid.UUID) error { return nil }

type recordingWebhookRegistry struct {
	mu            sync.Mutex
	deactivations []string
	registrations []string
	onDeactivate  func(token string)
	onRegister    func(token string)
}

func (r *recordingWebhookRegistry) Register(token string, _ uuid.UUID, _ string, _ *string) {
	r.mu.Lock()
	r.registrations = append(r.registrations, token)
	cb := r.onRegister
	r.mu.Unlock()
	if cb != nil {
		cb(token)
	}
}

func (r *recordingWebhookRegistry) Deactivate(token string) {
	r.mu.Lock()
	r.deactivations = append(r.deactivations, token)
	cb := r.onDeactivate
	r.mu.Unlock()
	if cb != nil {
		cb(token)
	}
}

func (r *recordingWebhookRegistry) calls() ([]string, []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.deactivations...), append([]string(nil), r.registrations...)
}

type recordingChildTerminalHook struct {
	mu     sync.Mutex
	calls  []uuid.UUID
	onCall func(id uuid.UUID)
}

func (h *recordingChildTerminalHook) Hook(_ context.Context, id uuid.UUID) {
	h.mu.Lock()
	h.calls = append(h.calls, id)
	cb := h.onCall
	h.mu.Unlock()
	if cb != nil {
		cb(id)
	}
}

func (h *recordingChildTerminalHook) called() []uuid.UUID {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]uuid.UUID(nil), h.calls...)
}

// expiryInstanceRepo instruments the real instance repository. Writes made by
// the Manager pass through here; the competing writes committed by the Get and
// FailExpiredWebhookWait wrappers use the embedded real repository directly so
// they are not mistaken for writes by the expiry path itself. Every write in
// the instance repository port is recorded here, so an unexpected pre-guard
// write cannot slip through the embedded implementation unnoticed.
type expiryInstanceRepo struct {
	*InstanceRepo

	mu                  sync.Mutex
	writes              []string
	writesBeforeGuarded [][]string
	guardedTokens       []string
	guardedResults      []bool
	onGet               func(ctx context.Context, id uuid.UUID, snapshot *instance.Instance)
	beforeGuarded       func(ctx context.Context, id uuid.UUID, token string)
}

func (r *expiryInstanceRepo) noteWrite(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.writes = append(r.writes, name)
}

func (r *expiryInstanceRepo) Create(ctx context.Context, inst *instance.Instance) error {
	r.noteWrite("Create")
	return r.InstanceRepo.Create(ctx, inst)
}

func (r *expiryInstanceRepo) Get(ctx context.Context, id uuid.UUID) (*instance.Instance, error) {
	inst, err := r.InstanceRepo.Get(ctx, id)
	if err != nil {
		return inst, err
	}
	r.mu.Lock()
	cb := r.onGet
	r.mu.Unlock()
	if cb != nil {
		cb(ctx, id, inst)
	}
	return inst, nil
}

func (r *expiryInstanceRepo) FailExpiredWebhookWait(ctx context.Context, id uuid.UUID, token string, failedNodeID string) (bool, error) {
	r.mu.Lock()
	r.guardedTokens = append(r.guardedTokens, token)
	r.writesBeforeGuarded = append(r.writesBeforeGuarded, append([]string(nil), r.writes...))
	before := r.beforeGuarded
	r.mu.Unlock()
	if before != nil {
		before(ctx, id, token)
	}
	ok, err := r.InstanceRepo.FailExpiredWebhookWait(ctx, id, token, failedNodeID)
	r.mu.Lock()
	r.guardedResults = append(r.guardedResults, ok)
	r.mu.Unlock()
	return ok, err
}

func (r *expiryInstanceRepo) UpdateState(ctx context.Context, id uuid.UUID, state instance.State) error {
	r.noteWrite("UpdateState")
	return r.InstanceRepo.UpdateState(ctx, id, state)
}

func (r *expiryInstanceRepo) UpdateVariables(ctx context.Context, id uuid.UUID, variables map[string]any) error {
	r.noteWrite("UpdateVariables")
	return r.InstanceRepo.UpdateVariables(ctx, id, variables)
}

func (r *expiryInstanceRepo) UpdateCurrentNode(ctx context.Context, id uuid.UUID, nodeID string) error {
	r.noteWrite("UpdateCurrentNode")
	return r.InstanceRepo.UpdateCurrentNode(ctx, id, nodeID)
}

func (r *expiryInstanceRepo) SetFailed(ctx context.Context, id uuid.UUID, failedNodeID string) error {
	r.noteWrite("SetFailed")
	return r.InstanceRepo.SetFailed(ctx, id, failedNodeID)
}

func (r *expiryInstanceRepo) SetCompleted(ctx context.Context, id uuid.UUID) error {
	r.noteWrite("SetCompleted")
	return r.InstanceRepo.SetCompleted(ctx, id)
}

func (r *expiryInstanceRepo) RestorePaused(ctx context.Context, id uuid.UUID, restore instance.PauseRestore) error {
	r.noteWrite("RestorePaused")
	return r.InstanceRepo.RestorePaused(ctx, id, restore)
}

func (r *expiryInstanceRepo) UpdatePriority(ctx context.Context, id uuid.UUID, priority instance.Priority) error {
	r.noteWrite("UpdatePriority")
	return r.InstanceRepo.UpdatePriority(ctx, id, priority)
}

func (r *expiryInstanceRepo) SetWaiting(ctx context.Context, id uuid.UUID, waitingUntil *time.Time) error {
	r.noteWrite("SetWaiting")
	return r.InstanceRepo.SetWaiting(ctx, id, waitingUntil)
}

func (r *expiryInstanceRepo) SetWebhookFields(ctx context.Context, id uuid.UUID, token *string, secretHash *string) error {
	r.noteWrite("SetWebhookFields")
	return r.InstanceRepo.SetWebhookFields(ctx, id, token, secretHash)
}

func (r *expiryInstanceRepo) SetWebhookReceived(ctx context.Context, id uuid.UUID, receivedAt time.Time) error {
	r.noteWrite("SetWebhookReceived")
	return r.InstanceRepo.SetWebhookReceived(ctx, id, receivedAt)
}

// expiryQueueRepo commits a competing write after the real waiting-webhook
// listing returns, but before RecoverWebhooks acts on the listed snapshot.
type expiryQueueRepo struct {
	*QueueRepo
	afterListWebhook func(ctx context.Context)
}

func (r *expiryQueueRepo) ListWaitingWithWebhook(ctx context.Context) ([]instance.Instance, error) {
	list, err := r.QueueRepo.ListWaitingWithWebhook(ctx)
	if err == nil && r.afterListWebhook != nil {
		r.afterListWebhook(ctx)
	}
	return list, err
}

// failingExpiryInstanceRepo makes the guarded write itself fail. The live and
// recovery entry points must then leave the wait untouched and must not fall
// back to the old clear-then-SetFailed pair.
type failingExpiryInstanceRepo struct {
	*InstanceRepo
	err          error
	guardedCalls int
}

func (r *failingExpiryInstanceRepo) FailExpiredWebhookWait(context.Context, uuid.UUID, string, string) (bool, error) {
	r.guardedCalls++
	return false, r.err
}

func newExpiryManager(t *testing.T, instances instance.InstanceRepository, queues instance.QueueRepository) (*queue.Manager, *recordingWebhookRegistry, *recordingChildTerminalHook) {
	t.Helper()
	registry := &recordingWebhookRegistry{}
	hook := &recordingChildTerminalHook{}
	m := queue.NewManager(queues, instances, &config.Config{Queue: config.QueueConfig{GlobalCap: 10, PerUserCap: 5}}, expiryStarter{})
	m.SetWebhookRegistry(registry)
	m.SetChildTerminalHook(hook.Hook)
	return m, registry, hook
}

func createExpiryInstance(t *testing.T, instances *InstanceRepo, state instance.State, nodeID string) *instance.Instance {
	t.Helper()
	inst := newTestInstance(t, localUserID(t))
	inst.State = state
	if nodeID != "" {
		inst.CurrentNodeID = &nodeID
	}
	require.NoError(t, instances.Create(context.Background(), inst))
	return inst
}

func armExpiryWait(t *testing.T, instances *InstanceRepo, id uuid.UUID, token, hash string, waitingUntil time.Time) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, instances.SetWebhookFields(ctx, id, &token, &hash))
	require.NoError(t, instances.SetWaiting(ctx, id, &waitingUntil))
}

// restartAsDelivery mirrors the webhook handler's delivery path: the receipt is
// stamped and the run is requeued and started again.
func restartAsDelivery(t *testing.T, instances *InstanceRepo, queues *QueueRepo, id uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	now := time.Now()
	require.NoError(t, instances.SetWebhookReceived(ctx, id, now))
	require.NoError(t, queues.SetQueued(ctx, id, now))
	require.NoError(t, instances.UpdateState(ctx, id, instance.StateRunning))
}

func readWholeInstanceRow(t *testing.T, db testDB, id uuid.UUID) map[string]any {
	t.Helper()
	rows, err := db.DB.Query(`SELECT * FROM instances WHERE id = ?`, uuidToString(id))
	require.NoError(t, err)
	defer rows.Close()

	cols, err := rows.Columns()
	require.NoError(t, err)
	require.True(t, rows.Next())
	values := make([]any, len(cols))
	dest := make([]any, len(cols))
	for i := range values {
		dest[i] = &values[i]
	}
	require.NoError(t, rows.Scan(dest...))
	require.NoError(t, rows.Err())

	row := make(map[string]any, len(cols))
	for i, col := range cols {
		if b, ok := values[i].([]byte); ok {
			row[col] = string(b)
			continue
		}
		row[col] = values[i]
	}
	return row
}

func TestWebhookExpiry_RunRestartedMeanwhileIsUntouched(t *testing.T) {
	ctx := context.Background()
	db := setupTestDB(t)
	instances := NewInstanceRepo(db.DB)
	queues := NewQueueRepo(db.DB)

	wrapped := &expiryInstanceRepo{InstanceRepo: instances}
	wrapped.onGet = func(ctx context.Context, id uuid.UUID, _ *instance.Instance) {
		// The delivery commits after the Manager read the waiting snapshot and
		// before OnTimerFired gets it back.
		restartAsDelivery(t, instances, queues, id)
	}
	m, registry, hook := newExpiryManager(t, wrapped, queues)

	inst := createExpiryInstance(t, instances, instance.StateRunning, "webhook-node")
	token := "tok-root"
	armExpiryWait(t, instances, inst.ID, token, "hash-root", time.Now().Add(time.Hour))

	require.NoError(t, m.OnTimerFired(ctx, inst.ID, queue.TimerTypeWebhook))

	got, err := instances.Get(ctx, inst.ID)
	require.NoError(t, err)
	assert.Equal(t, instance.StateRunning, got.State, "the delivery's restart must survive the stale expiry")
	require.NotNil(t, got.WebhookToken)
	assert.Equal(t, token, *got.WebhookToken, "the restart must keep its webhook binding")

	deactivations, _ := registry.calls()
	assert.Empty(t, deactivations, "a guarded miss must not deactivate the registry")
	assert.Empty(t, hook.called(), "a guarded miss must not tell a parent its child ended")

	assert.Equal(t, []string{token}, wrapped.guardedTokens, "the expiry must call the guarded write exactly once with the token it read")
	assert.Equal(t, []bool{false}, wrapped.guardedResults)
	require.Len(t, wrapped.writesBeforeGuarded, 1)
	assert.Empty(t, wrapped.writesBeforeGuarded[0], "no instance write may reach the repository before the guarded write")
}

func TestWebhookExpiry_RetryArmedNewWaitDuringExpiryIsUntouched(t *testing.T) {
	ctx := context.Background()
	db := setupTestDB(t)
	instances := NewInstanceRepo(db.DB)
	queues := NewQueueRepo(db.DB)

	const newToken = "tok-retry-new"
	newHash := "hash-retry-new"
	wrapped := &expiryInstanceRepo{InstanceRepo: instances}
	wrapped.onGet = func(ctx context.Context, id uuid.UUID, _ *instance.Instance) {
		// A retry re-arms the same node with a newer token after the Manager read
		// the old waiting snapshot.
		require.NoError(t, instances.SetWebhookFields(ctx, id, ptr(newToken), &newHash))
		until := time.Now().Add(time.Hour)
		require.NoError(t, instances.SetWaiting(ctx, id, &until))
	}
	m, registry, hook := newExpiryManager(t, wrapped, queues)

	inst := createExpiryInstance(t, instances, instance.StateRunning, "webhook-node")
	armExpiryWait(t, instances, inst.ID, "tok-retry-old", "hash-retry-old", time.Now().Add(time.Hour))

	require.NoError(t, m.OnTimerFired(ctx, inst.ID, queue.TimerTypeWebhook))

	got, err := instances.Get(ctx, inst.ID)
	require.NoError(t, err)
	assert.Equal(t, instance.StateWaiting, got.State, "an expiry armed for the old token must not fail the newer wait")
	require.NotNil(t, got.WebhookToken)
	assert.Equal(t, newToken, *got.WebhookToken)
	require.NotNil(t, got.WebhookSecretHash)
	assert.Equal(t, newHash, *got.WebhookSecretHash, "the newer wait keeps its secret hash")

	deactivations, _ := registry.calls()
	assert.Empty(t, deactivations)
	assert.Empty(t, hook.called())
	assert.Equal(t, []bool{false}, wrapped.guardedResults)
}

func TestWebhookExpiry_CompetingCommitJustBeforeGuardedWrite(t *testing.T) {
	ctx := context.Background()
	db := setupTestDB(t)
	instances := NewInstanceRepo(db.DB)
	queues := NewQueueRepo(db.DB)

	wrapped := &expiryInstanceRepo{InstanceRepo: instances}
	wrapped.beforeGuarded = func(ctx context.Context, id uuid.UUID, _ string) {
		// The delivery commits after the Manager read AND after it reached the
		// guarded write, but before the write itself executes.
		restartAsDelivery(t, instances, queues, id)
	}
	m, registry, hook := newExpiryManager(t, wrapped, queues)

	inst := createExpiryInstance(t, instances, instance.StateRunning, "webhook-node")
	token := "tok-competing"
	armExpiryWait(t, instances, inst.ID, token, "hash-competing", time.Now().Add(time.Hour))

	require.NoError(t, m.OnTimerFired(ctx, inst.ID, queue.TimerTypeWebhook))

	got, err := instances.Get(ctx, inst.ID)
	require.NoError(t, err)
	assert.Equal(t, instance.StateRunning, got.State)
	require.NotNil(t, got.WebhookToken)
	assert.Equal(t, token, *got.WebhookToken)
	assert.Equal(t, []bool{false}, wrapped.guardedResults, "the guard must be the write itself, not a second read")

	deactivations, _ := registry.calls()
	assert.Empty(t, deactivations)
	assert.Empty(t, hook.called())
}

func TestWebhookExpiry_TokenlessWaitIsNoOp(t *testing.T) {
	ctx := context.Background()
	db := setupTestDB(t)
	instances := NewInstanceRepo(db.DB)
	queues := NewQueueRepo(db.DB)
	m, registry, hook := newExpiryManager(t, instances, queues)

	inst := createExpiryInstance(t, instances, instance.StateRunning, "timer-delay-node")
	until := time.Now().Add(time.Hour)
	require.NoError(t, instances.SetWaiting(ctx, inst.ID, &until))

	before := readWholeInstanceRow(t, db, inst.ID)
	require.NoError(t, m.OnTimerFired(ctx, inst.ID, queue.TimerTypeWebhook))
	after := readWholeInstanceRow(t, db, inst.ID)

	assert.Equal(t, before, after, "a timer for a wait that is gone must write nothing at all")
	deactivations, registrations := registry.calls()
	assert.Empty(t, deactivations)
	assert.Empty(t, registrations)
	assert.Empty(t, hook.called())
}

func TestWebhookExpiry_ExpiredWaitFails(t *testing.T) {
	ctx := context.Background()
	db := setupTestDB(t)
	instances := NewInstanceRepo(db.DB)
	queues := NewQueueRepo(db.DB)
	m, registry, hook := newExpiryManager(t, instances, queues)

	const nodeID = "webhook-node"
	inst := createExpiryInstance(t, instances, instance.StateRunning, nodeID)
	token := "tok-expired"
	armExpiryWait(t, instances, inst.ID, token, "hash-expired", time.Now().Add(time.Hour))
	require.NoError(t, instances.SetWebhookReceived(ctx, inst.ID, time.Now()),
		"the fixture must start with a receipt, so the unbind has one to clear")

	var deactivateRow, hookRow map[string]any
	registry.onDeactivate = func(string) {
		deactivateRow = readWholeInstanceRow(t, db, inst.ID)
	}
	hook.onCall = func(uuid.UUID) {
		hookRow = readWholeInstanceRow(t, db, inst.ID)
	}

	require.NoError(t, m.OnTimerFired(ctx, inst.ID, queue.TimerTypeWebhook))

	got, err := instances.Get(ctx, inst.ID)
	require.NoError(t, err)
	assert.Equal(t, instance.StateFailed, got.State)
	require.NotNil(t, got.FailedNodeID)
	assert.Equal(t, nodeID, *got.FailedNodeID)
	assert.NotNil(t, got.CompletedAt)
	assert.Nil(t, got.WebhookToken)
	assert.Nil(t, got.WebhookSecretHash)
	assert.Nil(t, got.WebhookReceivedAt)

	deactivations, _ := registry.calls()
	assert.Equal(t, []string{token}, deactivations)
	assert.Equal(t, []uuid.UUID{inst.ID}, hook.called())

	require.NotNil(t, deactivateRow)
	assert.Equal(t, "failed", deactivateRow["state"], "the registry must be deactivated only after the guarded write")
	assert.Nil(t, deactivateRow["webhook_token"])
	assert.Nil(t, deactivateRow["webhook_secret_hash"])
	assert.Nil(t, deactivateRow["webhook_received_at"])

	require.NotNil(t, hookRow)
	assert.Equal(t, "failed", hookRow["state"])
	assert.Nil(t, hookRow["webhook_token"])
	assert.Nil(t, hookRow["webhook_secret_hash"])
	assert.Nil(t, hookRow["webhook_received_at"])
}

func TestRecoverWebhooks_ExpiredWaitRestartedMeanwhileIsUntouched(t *testing.T) {
	ctx := context.Background()
	db := setupTestDB(t)
	instances := NewInstanceRepo(db.DB)
	queues := NewQueueRepo(db.DB)

	inst := createExpiryInstance(t, instances, instance.StateRunning, "webhook-node")
	token := "tok-recover-restarted"
	armExpiryWait(t, instances, inst.ID, token, "hash-recover-restarted", time.Now().Add(-time.Hour))

	wrappedQueue := &expiryQueueRepo{QueueRepo: queues}
	wrappedQueue.afterListWebhook = func(ctx context.Context) {
		restartAsDelivery(t, instances, queues, inst.ID)
	}
	m, registry, hook := newExpiryManager(t, instances, wrappedQueue)

	require.NoError(t, m.RecoverWebhooks(ctx))

	got, err := instances.Get(ctx, inst.ID)
	require.NoError(t, err)
	assert.Equal(t, instance.StateRunning, got.State)
	require.NotNil(t, got.WebhookToken)
	assert.Equal(t, token, *got.WebhookToken, "the restart keeps its token")
	require.NotNil(t, got.WebhookSecretHash)
	assert.Equal(t, "hash-recover-restarted", *got.WebhookSecretHash)
	assert.NotNil(t, got.WebhookReceivedAt)

	deactivations, registrations := registry.calls()
	assert.Empty(t, deactivations, "a guarded miss must not deactivate a token")
	assert.Empty(t, registrations, "a guarded miss must not register a token")
	assert.Empty(t, hook.called())
}

func TestRecoverWebhooks_ExpiredWaitFailsAndUnbinds(t *testing.T) {
	ctx := context.Background()
	db := setupTestDB(t)
	instances := NewInstanceRepo(db.DB)
	queues := NewQueueRepo(db.DB)

	const nodeID = "webhook-node"
	inst := createExpiryInstance(t, instances, instance.StateRunning, nodeID)
	token := "tok-recover-expired"
	armExpiryWait(t, instances, inst.ID, token, "hash-recover-expired", time.Now().Add(-time.Hour))
	require.NoError(t, instances.SetWebhookReceived(ctx, inst.ID, time.Now()),
		"the fixture must start with a receipt, so the unbind has one to clear")

	m, registry, hook := newExpiryManager(t, instances, queues)

	var deactivateRow, hookRow map[string]any
	registry.onDeactivate = func(string) {
		deactivateRow = readWholeInstanceRow(t, db, inst.ID)
	}
	hook.onCall = func(uuid.UUID) {
		hookRow = readWholeInstanceRow(t, db, inst.ID)
	}

	require.NoError(t, m.RecoverWebhooks(ctx))

	got, err := instances.Get(ctx, inst.ID)
	require.NoError(t, err)
	assert.Equal(t, instance.StateFailed, got.State)
	require.NotNil(t, got.FailedNodeID)
	assert.Equal(t, nodeID, *got.FailedNodeID)
	assert.Nil(t, got.WebhookToken)
	assert.Nil(t, got.WebhookSecretHash)
	assert.Nil(t, got.WebhookReceivedAt)

	deactivations, _ := registry.calls()
	assert.Equal(t, []string{token}, deactivations)
	assert.Equal(t, []uuid.UUID{inst.ID}, hook.called())

	require.NotNil(t, deactivateRow)
	assert.Equal(t, "failed", deactivateRow["state"], "recovery must deactivate only after the guarded write")
	assert.Nil(t, deactivateRow["webhook_token"])
	assert.Nil(t, deactivateRow["webhook_secret_hash"])
	assert.Nil(t, deactivateRow["webhook_received_at"])

	require.NotNil(t, hookRow)
	assert.Equal(t, "failed", hookRow["state"])
	assert.Nil(t, hookRow["webhook_token"])
	assert.Nil(t, hookRow["webhook_secret_hash"])
	assert.Nil(t, hookRow["webhook_received_at"])
}

func TestWebhookExpiry_GuardedWriteErrorLeavesWaitIntact(t *testing.T) {
	ctx := context.Background()
	db := setupTestDB(t)
	instances := NewInstanceRepo(db.DB)
	queues := NewQueueRepo(db.DB)

	guardedErr := errors.New("guarded webhook write unavailable")
	wrapped := &failingExpiryInstanceRepo{InstanceRepo: instances, err: guardedErr}
	m, registry, hook := newExpiryManager(t, wrapped, queues)

	inst := createExpiryInstance(t, instances, instance.StateRunning, "webhook-node")
	token := "tok-guard-error"
	armExpiryWait(t, instances, inst.ID, token, "hash-guard-error", time.Now().Add(time.Hour))
	before := readWholeInstanceRow(t, db, inst.ID)

	err := m.OnTimerFired(ctx, inst.ID, queue.TimerTypeWebhook)
	require.ErrorIs(t, err, guardedErr, "a failing guarded write must reach the caller")

	after := readWholeInstanceRow(t, db, inst.ID)
	assert.Equal(t, before, after, "a failing guarded write must leave the whole row untouched")
	assert.Equal(t, 1, wrapped.guardedCalls)

	deactivations, registrations := registry.calls()
	assert.Empty(t, deactivations, "a failing guarded write must not deactivate the token")
	assert.Empty(t, registrations)
	assert.Empty(t, hook.called())
}

func TestRecoverWebhooks_GuardedWriteErrorLeavesWaitIntact(t *testing.T) {
	ctx := context.Background()
	db := setupTestDB(t)
	instances := NewInstanceRepo(db.DB)
	queues := NewQueueRepo(db.DB)

	inst := createExpiryInstance(t, instances, instance.StateRunning, "webhook-node")
	token := "tok-recover-guard-error"
	armExpiryWait(t, instances, inst.ID, token, "hash-recover-guard-error", time.Now().Add(-time.Hour))

	guardedErr := errors.New("guarded webhook write unavailable")
	wrapped := &failingExpiryInstanceRepo{InstanceRepo: instances, err: guardedErr}
	m, registry, hook := newExpiryManager(t, wrapped, queues)
	before := readWholeInstanceRow(t, db, inst.ID)

	require.NoError(t, m.RecoverWebhooks(ctx),
		"recovery logs a guarded-write failure for one wait and keeps going")

	after := readWholeInstanceRow(t, db, inst.ID)
	assert.Equal(t, before, after, "a failing guarded write must leave the whole row untouched")
	assert.Equal(t, 1, wrapped.guardedCalls)

	deactivations, registrations := registry.calls()
	assert.Empty(t, deactivations, "a failing guarded write must not deactivate the token")
	assert.Empty(t, registrations)
	assert.Empty(t, hook.called())
}
