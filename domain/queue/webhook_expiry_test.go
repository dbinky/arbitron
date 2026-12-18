package queue_test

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

// guardedMockInstanceRepo adds the optional ExpiredWebhookFailer collaborator to
// the manager's fake repository. The managed webhook-expiry tests need to drive
// the guarded write itself: how often it is called, what it is told, and what
// the Manager does when it fails or matches no row.
type guardedMockInstanceRepo struct {
	*mockInstanceRepo

	mu                    sync.Mutex
	calls                 []guardedCall
	errs                  map[uuid.UUID]error
	defaultWrote          bool
	setFailedCalls        int
	setWebhookFieldsCalls int
}

type guardedCall struct {
	id         uuid.UUID
	token      string
	failedNode string
}

func newGuardedMockInstanceRepo() *guardedMockInstanceRepo {
	return &guardedMockInstanceRepo{mockInstanceRepo: newMockInstanceRepo()}
}

func (r *guardedMockInstanceRepo) FailExpiredWebhookWait(_ context.Context, id uuid.UUID, token, failedNodeID string) (bool, error) {
	r.mu.Lock()
	r.calls = append(r.calls, guardedCall{id: id, token: token, failedNode: failedNodeID})
	err := r.errs[id]
	wrote := r.defaultWrote
	r.mu.Unlock()
	if err != nil {
		return false, err
	}
	if !wrote {
		return false, nil
	}

	// Mirror the real write's predicate so a reported success leaves the fake
	// row in the shape the guarded SQL would leave it: failed and unbound.
	r.mockInstanceRepo.mu.Lock()
	defer r.mockInstanceRepo.mu.Unlock()
	inst, ok := r.mockInstanceRepo.instances[id]
	if !ok || inst.State != instance.StateWaiting || inst.WebhookToken == nil || *inst.WebhookToken != token {
		return false, nil
	}
	inst.State = instance.StateFailed
	inst.FailedNodeID = &failedNodeID
	inst.WebhookToken = nil
	inst.WebhookSecretHash = nil
	inst.WebhookReceivedAt = nil
	return true, nil
}

func (r *guardedMockInstanceRepo) SetFailed(ctx context.Context, id uuid.UUID, failedNodeID string) error {
	r.mu.Lock()
	r.setFailedCalls++
	r.mu.Unlock()
	return r.mockInstanceRepo.SetFailed(ctx, id, failedNodeID)
}

func (r *guardedMockInstanceRepo) SetWebhookFields(ctx context.Context, id uuid.UUID, token *string, secretHash *string) error {
	r.mu.Lock()
	r.setWebhookFieldsCalls++
	r.mu.Unlock()
	return r.mockInstanceRepo.SetWebhookFields(ctx, id, token, secretHash)
}

func (r *guardedMockInstanceRepo) guardedCalls() []guardedCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]guardedCall(nil), r.calls...)
}

func (r *guardedMockInstanceRepo) writeCounts() (setFailed, setWebhookFields int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.setFailedCalls, r.setWebhookFieldsCalls
}

var errGuardedWebhookWrite = errors.New("guarded webhook write failed")

func newGuardedExpiryManager(repo *guardedMockInstanceRepo, qr *mockQueueRepo) (*queue.Manager, *mockWebhookRegistry) {
	cfg := &config.Config{Queue: config.QueueConfig{GlobalCap: 10, PerUserCap: 5}}
	m := queue.NewManager(qr, repo, cfg, newMockStarter())
	registry := &mockWebhookRegistry{}
	m.SetWebhookRegistry(registry)
	return m, registry
}

func TestOnTimerFired_WebhookTimeout_GuardedWriteErrorIsReturned(t *testing.T) {
	id := uuid.New()
	token := "tok-guard-error"
	nodeID := "webhook-node"

	repo := newGuardedMockInstanceRepo()
	repo.errs = map[uuid.UUID]error{id: errGuardedWebhookWrite}
	repo.instances[id] = &instance.Instance{
		ID:            id,
		State:         instance.StateWaiting,
		WebhookToken:  &token,
		CurrentNodeID: &nodeID,
	}
	m, registry := newGuardedExpiryManager(repo, newMockQueueRepo())
	var woken []uuid.UUID
	m.SetChildTerminalHook(func(_ context.Context, instanceID uuid.UUID) {
		woken = append(woken, instanceID)
	})

	err := m.OnTimerFired(context.Background(), id, queue.TimerTypeWebhook)
	require.ErrorIs(t, err, errGuardedWebhookWrite, "a failing guarded write must reach the caller")

	calls := repo.guardedCalls()
	require.Len(t, calls, 1)
	assert.Equal(t, guardedCall{id: id, token: token, failedNode: nodeID}, calls[0])

	registry.mu.Lock()
	assert.Empty(t, registry.deactivateCalls, "a write that failed must not deactivate the token")
	assert.Empty(t, registry.registerCalls)
	registry.mu.Unlock()
	assert.Empty(t, woken, "a write that failed must not announce a child terminal")

	inst, getErr := repo.Get(context.Background(), id)
	require.NoError(t, getErr)
	assert.Equal(t, instance.StateWaiting, inst.State)
	require.NotNil(t, inst.WebhookToken)
	assert.Equal(t, token, *inst.WebhookToken)

	setFailed, setWebhookFields := repo.writeCounts()
	assert.Zero(t, setFailed, "a failing guarded write must not fall back to SetFailed")
	assert.Zero(t, setWebhookFields, "a failing guarded write must not fall back to SetWebhookFields")
}

func TestOnTimerFired_WebhookTimeout_GuardedMissSkipsFallbackWrites(t *testing.T) {
	id := uuid.New()
	token := "tok-guard-miss"
	nodeID := "webhook-node"

	repo := newGuardedMockInstanceRepo()
	repo.defaultWrote = false
	repo.instances[id] = &instance.Instance{
		ID:            id,
		State:         instance.StateWaiting,
		WebhookToken:  &token,
		CurrentNodeID: &nodeID,
	}
	m, registry := newGuardedExpiryManager(repo, newMockQueueRepo())
	var woken []uuid.UUID
	m.SetChildTerminalHook(func(_ context.Context, instanceID uuid.UUID) {
		woken = append(woken, instanceID)
	})

	require.NoError(t, m.OnTimerFired(context.Background(), id, queue.TimerTypeWebhook))

	require.Len(t, repo.guardedCalls(), 1, "the guarded write must still be attempted once")
	registry.mu.Lock()
	assert.Empty(t, registry.deactivateCalls)
	assert.Empty(t, registry.registerCalls)
	registry.mu.Unlock()
	assert.Empty(t, woken)

	inst, err := repo.Get(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, instance.StateWaiting, inst.State)
	require.NotNil(t, inst.WebhookToken)
	assert.Equal(t, token, *inst.WebhookToken)

	setFailed, setWebhookFields := repo.writeCounts()
	assert.Zero(t, setFailed, "a guarded miss must not fall back to SetFailed")
	assert.Zero(t, setWebhookFields, "a guarded miss must not fall back to SetWebhookFields")
}

func TestOnTimerFired_WebhookTimeout_TokenlessGuardableRepoIsNoOp(t *testing.T) {
	id := uuid.New()

	repo := newGuardedMockInstanceRepo()
	repo.defaultWrote = true
	repo.instances[id] = &instance.Instance{
		ID:    id,
		State: instance.StateWaiting,
	}
	m, registry := newGuardedExpiryManager(repo, newMockQueueRepo())
	var woken []uuid.UUID
	m.SetChildTerminalHook(func(_ context.Context, instanceID uuid.UUID) {
		woken = append(woken, instanceID)
	})

	require.NoError(t, m.OnTimerFired(context.Background(), id, queue.TimerTypeWebhook))

	assert.Empty(t, repo.guardedCalls(), "a wait with no token must not reach the guarded write")
	registry.mu.Lock()
	assert.Empty(t, registry.deactivateCalls)
	assert.Empty(t, registry.registerCalls)
	registry.mu.Unlock()
	assert.Empty(t, woken)

	inst, err := repo.Get(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, instance.StateWaiting, inst.State)
	assert.Nil(t, inst.WebhookToken)

	setFailed, setWebhookFields := repo.writeCounts()
	assert.Zero(t, setFailed)
	assert.Zero(t, setWebhookFields)
}

func TestOnTimerFired_WebhookTimeout_NotWaitingGuardableRepoWritesNothing(t *testing.T) {
	id := uuid.New()
	token := "tok-cancelled"
	nodeID := "webhook-node"

	repo := newGuardedMockInstanceRepo()
	repo.defaultWrote = true
	repo.instances[id] = &instance.Instance{
		ID:            id,
		State:         instance.StateCancelled,
		WebhookToken:  &token,
		CurrentNodeID: &nodeID,
	}
	m, registry := newGuardedExpiryManager(repo, newMockQueueRepo())
	var woken []uuid.UUID
	m.SetChildTerminalHook(func(_ context.Context, instanceID uuid.UUID) {
		woken = append(woken, instanceID)
	})

	require.NoError(t, m.OnTimerFired(context.Background(), id, queue.TimerTypeWebhook))

	assert.Empty(t, repo.guardedCalls(), "a terminal row must not reach the guarded write")
	registry.mu.Lock()
	assert.Empty(t, registry.deactivateCalls)
	registry.mu.Unlock()
	assert.Empty(t, woken)

	inst, err := repo.Get(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, instance.StateCancelled, inst.State)
	require.NotNil(t, inst.WebhookToken)
	assert.Equal(t, token, *inst.WebhookToken)
}

func TestRecoverWebhooks_GuardedWriteErrorContinuesToNextWait(t *testing.T) {
	errID, okID := uuid.New(), uuid.New()
	errToken, okToken := "tok-recover-error", "tok-recover-ok"
	errNode, okNode := "webhook-error", "webhook-ok"
	pastDue := time.Now().Add(-time.Hour)

	qr := newMockQueueRepo()
	qr.waitingWithWebhook = []instance.Instance{
		{ID: errID, State: instance.StateWaiting, WebhookToken: &errToken, CurrentNodeID: &errNode, WaitingUntil: &pastDue},
		{ID: okID, State: instance.StateWaiting, WebhookToken: &okToken, CurrentNodeID: &okNode, WaitingUntil: &pastDue},
	}

	repo := newGuardedMockInstanceRepo()
	repo.defaultWrote = true
	repo.errs = map[uuid.UUID]error{errID: errGuardedWebhookWrite}
	repo.instances[errID] = &instance.Instance{ID: errID, State: instance.StateWaiting, WebhookToken: &errToken}
	repo.instances[okID] = &instance.Instance{ID: okID, State: instance.StateWaiting, WebhookToken: &okToken}

	m, registry := newGuardedExpiryManager(repo, qr)
	var woken []uuid.UUID
	m.SetChildTerminalHook(func(_ context.Context, instanceID uuid.UUID) {
		woken = append(woken, instanceID)
	})

	require.NoError(t, m.RecoverWebhooks(context.Background()),
		"a guarded write that fails for one wait must not abort recovery for the rest")

	calls := repo.guardedCalls()
	require.Len(t, calls, 2)
	assert.Equal(t, guardedCall{id: errID, token: errToken, failedNode: errNode}, calls[0])
	assert.Equal(t, guardedCall{id: okID, token: okToken, failedNode: okNode}, calls[1])

	registry.mu.Lock()
	assert.Equal(t, []string{okToken}, registry.deactivateCalls,
		"only the wait whose guarded write succeeded may be deactivated")
	registry.mu.Unlock()
	assert.Equal(t, []uuid.UUID{okID}, woken,
		"only the wait whose guarded write succeeded may wake a parent")

	failedInst, err := repo.Get(context.Background(), errID)
	require.NoError(t, err)
	assert.Equal(t, instance.StateWaiting, failedInst.State)
	require.NotNil(t, failedInst.WebhookToken)
	assert.Equal(t, errToken, *failedInst.WebhookToken)

	recoveredInst, err := repo.Get(context.Background(), okID)
	require.NoError(t, err)
	assert.Equal(t, instance.StateFailed, recoveredInst.State)
	assert.Nil(t, recoveredInst.WebhookToken)
}

func TestRecoverWebhooks_GuardedMissSkipsSideEffectsAndWrites(t *testing.T) {
	id := uuid.New()
	token := "tok-recover-miss"
	nodeID := "webhook-node"
	pastDue := time.Now().Add(-time.Hour)

	qr := newMockQueueRepo()
	qr.waitingWithWebhook = []instance.Instance{
		{ID: id, State: instance.StateWaiting, WebhookToken: &token, CurrentNodeID: &nodeID, WaitingUntil: &pastDue},
	}

	repo := newGuardedMockInstanceRepo()
	repo.defaultWrote = false
	repo.instances[id] = &instance.Instance{ID: id, State: instance.StateWaiting, WebhookToken: &token}

	m, registry := newGuardedExpiryManager(repo, qr)
	var woken []uuid.UUID
	m.SetChildTerminalHook(func(_ context.Context, instanceID uuid.UUID) {
		woken = append(woken, instanceID)
	})

	require.NoError(t, m.RecoverWebhooks(context.Background()))

	calls := repo.guardedCalls()
	require.Len(t, calls, 1)
	assert.Equal(t, guardedCall{id: id, token: token, failedNode: nodeID}, calls[0])

	registry.mu.Lock()
	assert.Empty(t, registry.deactivateCalls)
	assert.Empty(t, registry.registerCalls)
	registry.mu.Unlock()
	assert.Empty(t, woken)

	inst, err := repo.Get(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, instance.StateWaiting, inst.State)
	require.NotNil(t, inst.WebhookToken)
	assert.Equal(t, token, *inst.WebhookToken)

	setFailed, setWebhookFields := repo.writeCounts()
	assert.Zero(t, setFailed, "a guarded miss must not fall back to SetFailed")
	assert.Zero(t, setWebhookFields, "a guarded miss must not fall back to SetWebhookFields")
}
