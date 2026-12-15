package engine_test

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type turnLeaseSetter interface {
	SetTurnLeases(engine.TurnLeaseStore, time.Duration)
}

// twoProcessLeases opens the same SQLite file twice: two server processes.
func twoProcessLeases(t *testing.T) (*sqlite.TurnLeaseRepo, *sqlite.TurnLeaseRepo) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "arbitron.db")
	open := func() *sqlite.TurnLeaseRepo {
		db, err := sqlite.Open(path)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })
		require.NoError(t, sqlite.RunMigrations(db))
		return sqlite.NewTurnLeaseRepo(db, t.Name())
	}
	return open(), open()
}

// blockingTurn makes every StreamChat block until release closes.
func blockingTurn(p *mockStreamingChatProvider, calls *int32, entered chan<- struct{}, release <-chan struct{}) {
	p.streamCallFn = func(ctx context.Context, _ engine.ChatRequest) (<-chan engine.ChatChunk, error) {
		atomic.AddInt32(calls, 1)
		entered <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		ch := make(chan engine.ChatChunk, 2)
		ch <- engine.ChatChunk{Token: "ok"}
		ch <- engine.ChatChunk{Done: true}
		close(ch)
		return ch, nil
	}
}

func TestConversationHandler_TurnLease_TwoProcessesExactlyOneRejection(t *testing.T) {
	instRepo, nodeExecRepo, llm, bus, queue, instanceID := conversationTestSetup(t)
	leaseA, leaseB := twoProcessLeases(t)
	procA := buildConversationHandler(instRepo, nodeExecRepo, llm, bus, queue)
	procB := buildConversationHandler(instRepo, nodeExecRepo, llm, bus, queue)
	procA.(turnLeaseSetter).SetTurnLeases(leaseA, time.Minute)
	procB.(turnLeaseSetter).SetTurnLeases(leaseB, time.Minute)

	var calls int32
	entered := make(chan struct{}, 4)
	release := make(chan struct{})
	blockingTurn(llm, &calls, entered, release)

	errA := make(chan error, 1)
	go func() { errA <- procA.HandleMessage(convoCtx(), instanceID, "from A") }()
	<-entered
	errB := procB.HandleMessage(convoCtx(), instanceID, "from B")
	assert.ErrorIs(t, errB, instance.ErrInteractiveTurnInProgress, "the second PROCESS is rejected")
	close(release)
	require.NoError(t, <-errA)
	assert.EqualValues(t, 1, atomic.LoadInt32(&calls), "exactly one turn reached the provider")

	// EndSession in the other process is also rejected while a turn holds the lease.
	release2 := make(chan struct{})
	blockingTurn(llm, &calls, entered, release2)
	go func() { errA <- procA.HandleMessage(convoCtx(), instanceID, "again") }()
	<-entered
	_, endErr := procB.EndSession(convoCtx(), instanceID)
	assert.ErrorIs(t, endErr, instance.ErrInteractiveTurnInProgress)
	close(release2)
	require.NoError(t, <-errA)
}

func TestConversationHandler_TurnLease_RenewalPreventsTakeover(t *testing.T) {
	instRepo, nodeExecRepo, llm, bus, queue, instanceID := conversationTestSetup(t)
	leaseA, leaseB := twoProcessLeases(t)
	procA := buildConversationHandler(instRepo, nodeExecRepo, llm, bus, queue)
	procB := buildConversationHandler(instRepo, nodeExecRepo, llm, bus, queue)
	procA.(turnLeaseSetter).SetTurnLeases(leaseA, 300*time.Millisecond)
	procB.(turnLeaseSetter).SetTurnLeases(leaseB, 300*time.Millisecond)

	var calls int32
	entered := make(chan struct{}, 4)
	release := make(chan struct{})
	blockingTurn(llm, &calls, entered, release)
	errA := make(chan error, 1)
	go func() { errA <- procA.HandleMessage(convoCtx(), instanceID, "long turn") }()
	<-entered
	time.Sleep(700 * time.Millisecond) // > 2x TTL: only renewal keeps A's lease alive
	assert.ErrorIs(t, procB.HandleMessage(convoCtx(), instanceID, "overlap?"), instance.ErrInteractiveTurnInProgress)
	close(release)
	require.NoError(t, <-errA)
	assert.EqualValues(t, 1, atomic.LoadInt32(&calls))
}

func TestConversationHandler_TurnLease_ExpiredButLiveOwnerRejectsSecondDispatch(t *testing.T) {
	instRepo, nodeExecRepo, llm, bus, queue, instanceID := conversationTestSetup(t)
	crashed, survivor := twoProcessLeases(t)
	_, err := crashed.Acquire(context.Background(), engine.RunLeaseKey(instanceID), 50*time.Millisecond) // never renewed nor released
	require.NoError(t, err)

	h := buildConversationHandler(instRepo, nodeExecRepo, llm, bus, queue)
	h.(turnLeaseSetter).SetTurnLeases(survivor, time.Minute)
	var calls int32
	llm.streamCallFn = func(ctx context.Context, req engine.ChatRequest) (<-chan engine.ChatChunk, error) {
		atomic.AddInt32(&calls, 1)
		return cannedStream([]string{"back"}, 1, 1)(ctx, req)
	}
	assert.ErrorIs(t, h.HandleMessage(convoCtx(), instanceID, "too soon"), instance.ErrInteractiveTurnInProgress)
	time.Sleep(80 * time.Millisecond) // past expiry
	assert.ErrorIs(t, h.HandleMessage(convoCtx(), instanceID, "after expiry"), instance.ErrInteractiveTurnInProgress,
		"expiry alone never reclaims an occupied lease; P4 T10 recovers it with a durable proof (P4 T2 Cycle 2b)")
	assert.EqualValues(t, 0, atomic.LoadInt32(&calls), "no overlapping turn reached the provider")
}

// losingStore loses the lease on the first renewal.
type losingStore struct{ engine.TurnLeaseStore }

func (losingStore) Renew(context.Context, engine.TurnLease, time.Duration) (engine.TurnLease, error) {
	return engine.TurnLease{}, engine.ErrTurnLeaseLost
}

func TestConversationHandler_TurnLease_LostLeaseAbortsTurnWithoutPersisting(t *testing.T) {
	instRepo, nodeExecRepo, llm, bus, queue, instanceID := conversationTestSetup(t)
	h := buildConversationHandler(instRepo, nodeExecRepo, llm, bus, queue)
	h.(turnLeaseSetter).SetTurnLeases(losingStore{engine.NewMemoryTurnLeaseStore()}, 30*time.Millisecond)
	llm.streamCallFn = func(ctx context.Context, _ engine.ChatRequest) (<-chan engine.ChatChunk, error) {
		ch := make(chan engine.ChatChunk)
		go func() { <-ctx.Done(); close(ch) }()
		return ch, nil
	}
	err := h.HandleMessage(convoCtx(), instanceID, "doomed")
	require.Error(t, err)
	assert.True(t, errors.Is(err, engine.ErrTurnLeaseLost), "got %v", err)
	exec, gerr := nodeExecRepo.GetByInstanceAndNode(context.Background(), instanceID, "interact")
	require.NoError(t, gerr)
	assert.Len(t, extractMessages(t, exec.LLMConversation), 2, "nothing from the fenced turn is persisted")
}

func TestConversationHandler_SetTurnLeasesRejectsNil(t *testing.T) {
	instRepo, nodeExecRepo, llm, bus, queue, _ := conversationTestSetup(t)
	h := buildConversationHandler(instRepo, nodeExecRepo, llm, bus, queue)
	assert.Panics(t, func() { h.(turnLeaseSetter).SetTurnLeases(nil, time.Minute) })
	assert.Panics(t, func() { h.(turnLeaseSetter).SetTurnLeases(engine.NewMemoryTurnLeaseStore(), 0) })
}

// laterLosingStore loses the lease on the first renewal after lose is set.
type laterLosingStore struct {
	engine.TurnLeaseStore
	lose *atomic.Bool
}

func (s laterLosingStore) Renew(ctx context.Context, l engine.TurnLease, ttl time.Duration) (engine.TurnLease, error) {
	if s.lose.Load() {
		return engine.TurnLease{}, engine.ErrTurnLeaseLost
	}
	return s.TurnLeaseStore.Renew(ctx, l, ttl)
}

// commitThenLose commits the turn, then loses the lease before returning.
type commitThenLose struct {
	instance.InteractiveWaitCompleter
	lose *atomic.Bool
	lost *atomic.Bool // the lease was in fact lost after the commit
}

func (c commitThenLose) PersistInteractiveTurnAtNode(ctx context.Context, id uuid.UUID, nodeID string, exec *instance.NodeExecution) (bool, error) {
	ok, err := c.InteractiveWaitCompleter.PersistInteractiveTurnAtNode(ctx, id, nodeID, exec)
	c.lose.Store(true)
	select {
	case <-ctx.Done():
		c.lost.Store(errors.Is(context.Cause(ctx), engine.ErrTurnLeaseLost))
	case <-time.After(2 * time.Second):
	}
	return ok, err
}

// A lease lost after the turn committed does not make the committed turn a
// failure: the history is written, so the caller hears success.
func TestConversationHandler_TurnLease_LostAfterCommitKeepsTheCommittedTurn(t *testing.T) {
	instRepo, nodeExecRepo, llm, bus, queue, instanceID := conversationTestSetup(t)
	h, completer := newGuardedConversationHandlerWith(instRepo, nodeExecRepo, streamSelector(llm), interactiveResolver(), bus, queue)
	lose, lost := &atomic.Bool{}, &atomic.Bool{}
	h.(turnLeaseSetter).SetTurnLeases(laterLosingStore{engine.NewMemoryTurnLeaseStore(), lose}, 30*time.Millisecond)
	h.(interface {
		SetWaitCompleter(instance.InteractiveWaitCompleter)
	}).SetWaitCompleter(commitThenLose{completer, lose, lost})
	llm.streamCallFn = cannedStream([]string{"done"}, 1, 1)
	require.NoError(t, h.HandleMessage(convoCtx(), instanceID, "commit me"))
	require.True(t, lost.Load(), "the lease was lost after the commit, so the test exercised the regression")
	exec, err := nodeExecRepo.GetByInstanceAndNode(context.Background(), instanceID, "interact")
	require.NoError(t, err)
	assert.Len(t, extractMessages(t, exec.LLMConversation), 4, "the committed turn's history stands")
}

// A synchronous turn runs under its caller's deadline: the provider sees it,
// so a subprocess or HTTP call can bound itself by the request's budget.
func TestConversationHandler_TurnLease_SyncTurnKeepsTheCallerDeadline(t *testing.T) {
	instRepo, nodeExecRepo, llm, bus, queue, instanceID := conversationTestSetup(t)
	h := buildConversationHandler(instRepo, nodeExecRepo, llm, bus, queue)
	h.(turnLeaseSetter).SetTurnLeases(engine.NewMemoryTurnLeaseStore(), time.Minute)
	want := time.Now().Add(time.Hour)
	var got time.Time
	var ok bool
	llm.streamCallFn = func(ctx context.Context, req engine.ChatRequest) (<-chan engine.ChatChunk, error) {
		got, ok = ctx.Deadline()
		return cannedStream([]string{"done"}, 1, 1)(ctx, req)
	}
	ctx, cancel := context.WithDeadline(convoCtx(), want)
	defer cancel()
	require.NoError(t, h.HandleMessage(ctx, instanceID, "bounded"))
	require.True(t, ok, "the provider sees a deadline")
	assert.True(t, got.Equal(want), "got %v, want %v", got, want)
}

// ctxRecordingInstances records the context of every instance read.
type ctxRecordingInstances struct {
	*mockInstanceRepo
	mu   sync.Mutex
	ctxs []context.Context
}

func (r *ctxRecordingInstances) Get(ctx context.Context, id uuid.UUID) (*instance.Instance, error) {
	r.mu.Lock()
	r.ctxs = append(r.ctxs, ctx)
	r.mu.Unlock()
	return r.mockInstanceRepo.Get(ctx, id)
}

// Ending a synchronous turn releases what claimTurn tied to the caller: the
// turn's context (the one claimTurn's guarded reload runs under) is done once
// the call returns, though the caller's context lives on and no lease store
// would cancel it.
func TestConversationHandler_SyncTurnContextEndsWithTheTurn(t *testing.T) {
	instRepo, nodeExecRepo, llm, bus, queue, instanceID := conversationTestSetup(t)
	rec := &ctxRecordingInstances{mockInstanceRepo: instRepo}
	h := newGuardedConversationHandler(rec, nodeExecRepo, streamSelector(llm), interactiveResolver(), bus, queue)
	llm.streamCallFn = cannedStream([]string{"done"}, 1, 1)
	caller, cancel := context.WithCancel(convoCtx())
	defer cancel()
	require.NoError(t, h.HandleMessage(caller, instanceID, "short"))
	rec.mu.Lock()
	defer rec.mu.Unlock()
	require.GreaterOrEqual(t, len(rec.ctxs), 2, "a preliminary read and the guarded reload")
	assert.NoError(t, rec.ctxs[0].Err(), "the preliminary read runs under the live caller context")
	assert.Error(t, rec.ctxs[1].Err(), "the turn context outlived the turn")
	assert.NoError(t, caller.Err(), "the caller's context is untouched")
}

// Every caller bridge a synchronous turn registers is unregistered when the
// turn ends, so a long-lived caller context (a websocket) does not retain
// turn contexts until it disconnects.
func TestConversationHandler_SyncTurnUnregistersTheCallerBridge(t *testing.T) {
	var registered, stopped atomic.Int32
	restore := engine.SetContextAfterFunc(func(ctx context.Context, f func()) func() bool {
		registered.Add(1)
		stop := context.AfterFunc(ctx, f)
		return func() bool { stopped.Add(1); return stop() }
	})
	defer restore()
	instRepo, nodeExecRepo, llm, bus, queue, instanceID := conversationTestSetup(t)
	h := buildConversationHandler(instRepo, nodeExecRepo, llm, bus, queue)
	llm.streamCallFn = cannedStream([]string{"done"}, 1, 1)
	caller, cancel := context.WithCancel(convoCtx())
	defer cancel()
	require.NoError(t, h.HandleMessage(caller, instanceID, "short"))
	require.Positive(t, registered.Load(), "the turn registered a caller bridge")
	assert.Equal(t, registered.Load(), stopped.Load(), "every bridge is unregistered when the turn ends")
}
