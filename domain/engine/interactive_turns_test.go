package engine_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// --- fakes ------------------------------------------------------------------

// memTurnRepo is an in-memory InteractiveTurnRepository honoring every
// argument that decides behaviour: Get matches BOTH ids, Complete/Fail finish
// only a pending turn (Complete also matches the instance).
type memTurnRepo struct {
	mu               sync.Mutex
	turns            map[uuid.UUID]instance.InteractiveTurn
	order            []uuid.UUID
	createErr        error
	completeErr      error
	failErr          error
	completeFailures int // positive: fail this many writes; negative: permanent
}

func newMemTurnRepo() *memTurnRepo {
	return &memTurnRepo{turns: map[uuid.UUID]instance.InteractiveTurn{}}
}

func (r *memTurnRepo) Create(_ context.Context, t *instance.InteractiveTurn) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.createErr != nil {
		return r.createErr
	}
	if t.Status != instance.TurnPending {
		return fmt.Errorf("status must be pending, got %q", t.Status)
	}
	if _, dup := r.turns[t.ID]; dup {
		return fmt.Errorf("duplicate turn %s", t.ID)
	}
	r.turns[t.ID] = *t
	r.order = append(r.order, t.ID)
	return nil
}

func (r *memTurnRepo) Complete(ctx context.Context, t *instance.InteractiveTurn) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.completeErr != nil && r.completeFailures != 0 {
		if r.completeFailures > 0 {
			r.completeFailures--
		}
		return r.completeErr
	}
	cur, ok := r.turns[t.ID]
	if !ok || cur.InstanceID != t.InstanceID || cur.Status != instance.TurnPending {
		return fmt.Errorf("complete %s: %w", t.ID, instance.ErrTurnNotFound)
	}
	cur.Status = instance.TurnCompleted
	if t.Reply != nil {
		reply := *t.Reply
		cur.Reply = &reply
	}
	cur.SessionCompleted = t.SessionCompleted
	cur.Output = t.Output
	cur.CompletedAt = t.CompletedAt
	r.turns[t.ID] = cur
	return nil
}

func (r *memTurnRepo) Fail(ctx context.Context, id uuid.UUID, code, message string, at time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.failErr != nil {
		return r.failErr
	}
	cur, ok := r.turns[id]
	if !ok || cur.Status != instance.TurnPending {
		return fmt.Errorf("fail %s: %w", id, instance.ErrTurnNotFound)
	}
	cur.Status = instance.TurnFailed
	cur.ErrorCode = code
	cur.ErrorMessage = message
	cur.CompletedAt = &at
	r.turns[id] = cur
	return nil
}

func (r *memTurnRepo) Get(_ context.Context, instanceID, turnID uuid.UUID) (*instance.InteractiveTurn, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cur, ok := r.turns[turnID]
	if !ok || cur.InstanceID != instanceID {
		return nil, fmt.Errorf("turn %s: %w", turnID, instance.ErrTurnNotFound)
	}
	cp := cur
	return &cp, nil
}

func (r *memTurnRepo) FailPending(_ context.Context, code, message string, at time.Time) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for id, cur := range r.turns {
		if cur.Status == instance.TurnPending {
			cur.Status, cur.ErrorCode, cur.ErrorMessage, cur.CompletedAt = instance.TurnFailed, code, message, &at
			r.turns[id] = cur
			n++
		}
	}
	return n, nil
}

func (r *memTurnRepo) DeleteFinishedBefore(_ context.Context, cutoff time.Time) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for id, cur := range r.turns {
		if cur.Status != instance.TurnPending && cur.CompletedAt != nil && cur.CompletedAt.Before(cutoff) {
			delete(r.turns, id)
			n++
		}
	}
	return n, nil
}

func (r *memTurnRepo) all() []instance.InteractiveTurn {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]instance.InteractiveTurn, 0, len(r.order))
	for _, id := range r.order {
		if t, ok := r.turns[id]; ok {
			out = append(out, t)
		}
	}
	return out
}

// probeBus records the stored turn statuses at the moment each completion or
// error event is published, proving "store before publish".
type probeBus struct {
	*mockEventBus
	store *memTurnRepo
	mu    sync.Mutex
	seen  map[string][]instance.TurnStatus
}

func newProbeBus(store *memTurnRepo) *probeBus {
	return &probeBus{mockEventBus: newMockEventBus(), store: store, seen: map[string][]instance.TurnStatus{}}
}

func (b *probeBus) Publish(id uuid.UUID, e engine.Event) {
	key := ""
	switch e.Type {
	case engine.EventTypeInteractiveMessage:
		if d, ok := e.Data.(map[string]any); ok && d["role"] == "assistant" {
			key = "assistant"
		}
	case engine.EventTypeInteractiveEnded:
		key = "ended"
	case engine.EventTypeInteractiveError:
		key = "error"
	}
	if key != "" {
		b.mu.Lock()
		for _, t := range b.store.all() {
			b.seen[key] = append(b.seen[key], t.Status)
		}
		b.mu.Unlock()
	}
	b.mockEventBus.Publish(id, e)
}

func (b *probeBus) statusesAt(key string) []instance.TurnStatus {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]instance.TurnStatus(nil), b.seen[key]...)
}

type turnStoreSetter interface {
	SetTurnStore(instance.InteractiveTurnRepository)
}

type detachedWaiter interface {
	WaitDetachedTurns(time.Duration) bool
}

type turnFixture struct {
	t          *testing.T
	instances  *mockInstanceRepo
	nodeExecs  *mockNodeExecutionRepo
	llm        *mockStreamingChatProvider
	queue      *mockQueueManager
	completer  *guardedCompleter
	bus        *probeBus
	store      *memTurnRepo
	handler    engine.ConversationHandler
	svc        engine.InteractiveTurnService
	instanceID uuid.UUID
	lifetime   context.Context
	stop       context.CancelFunc
}

// newTurnFixture: the standard waiting interactive instance, a probe bus and a
// memory store. withStore/withLifetime select which composition seams ran.
func newTurnFixture(t *testing.T, withStore, withLifetime bool) *turnFixture {
	t.Helper()
	instRepo, nodeExecRepo, llm, _, queue, id := conversationTestSetup(t)
	store := newMemTurnRepo()
	bus := newProbeBus(store)
	h, completer := newGuardedConversationHandlerWith(instRepo, nodeExecRepo, streamSelector(llm), interactiveResolver(), bus, queue)
	if withStore {
		h.(turnStoreSetter).SetTurnStore(store)
	}
	svc, ok := h.(engine.InteractiveTurnService)
	require.True(t, ok, "the concrete conversation handler must implement InteractiveTurnService")
	life, stop := context.WithCancel(context.Background())
	t.Cleanup(func() { stop(); require.True(t, h.(detachedWaiter).WaitDetachedTurns(5*time.Second)) })
	if withLifetime {
		svc.SetLifetimeContext(life)
	}
	return &turnFixture{t: t, instances: instRepo, nodeExecs: nodeExecRepo, llm: llm, bus: bus, store: store,
		handler: h, svc: svc, instanceID: id, lifetime: life, stop: stop, queue: queue, completer: completer}
}

func (f *turnFixture) waitStatus(turnID uuid.UUID, want instance.TurnStatus) instance.InteractiveTurn {
	f.t.Helper()
	var got instance.InteractiveTurn
	require.Eventually(f.t, func() bool {
		tr, err := f.store.Get(context.Background(), f.instanceID, turnID)
		if err != nil {
			return false
		}
		got = *tr
		return tr.Status == want
	}, 5*time.Second, 10*time.Millisecond, "turn %s never reached %s", turnID, want)
	return got
}

func (f *turnFixture) mutateInstance(fn func(*instance.Instance)) {
	f.instances.mu.Lock()
	defer f.instances.mu.Unlock()
	fn(f.instances.instances[f.instanceID])
}

// blockingStream enters, then waits for release (or ctx cancellation) before
// emitting text and Done.
func blockingStream(entered chan<- struct{}, release <-chan struct{}, text string) func(context.Context, engine.ChatRequest) (<-chan engine.ChatChunk, error) {
	return func(ctx context.Context, _ engine.ChatRequest) (<-chan engine.ChatChunk, error) {
		entered <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		ch := make(chan engine.ChatChunk, 2)
		ch <- engine.ChatChunk{Token: text}
		ch <- engine.ChatChunk{Done: true}
		close(ch)
		return ch, nil
	}
}

func otherUserCtx() context.Context {
	return identity.WithIdentity(context.Background(), identity.Identity{UserID: uuid.New(), Username: "other", Role: identity.RoleUser})
}

const defaultClientMessage = "An error occurred processing your request"

// --- happy path -------------------------------------------------------------

func TestAcceptMessage_ReturnsPendingReceiptThenCompletedResult(t *testing.T) {
	f := newTurnFixture(t, true, true)
	entered, release := make(chan struct{}, 1), make(chan struct{})
	f.llm.streamCallFn = blockingStream(entered, release, "Sure, I can help.")
	type acceptance struct {
		turn instance.InteractiveTurn
		err  error
	}
	receipt := make(chan acceptance, 1)
	go func() {
		turn, err := f.svc.AcceptMessage(convoCtx(), f.instanceID, "Help me")
		receipt <- acceptance{turn, err}
	}()
	var turn instance.InteractiveTurn
	select {
	case accepted := <-receipt:
		require.NoError(t, accepted.err)
		turn = accepted.turn
	case <-time.After(5 * time.Second):
		t.Fatal("acceptance waited for the blocked provider")
	}
	<-entered
	pending, err := f.store.Get(convoCtx(), f.instanceID, turn.ID)
	require.NoError(t, err)
	assert.Equal(t, instance.TurnPending, pending.Status, "receipt is durable while the provider is still blocked")
	assert.Nil(t, pending.Reply)
	assert.Empty(t, f.bus.statusesAt("assistant"))
	assert.NotEqual(t, uuid.Nil, turn.ID)
	assert.Equal(t, f.instanceID, turn.InstanceID)
	assert.Equal(t, "interact", turn.NodeID)
	assert.Equal(t, instance.TurnPending, turn.Status)
	exec, err := f.nodeExecs.GetByInstanceAndNode(context.Background(), f.instanceID, "interact")
	require.NoError(t, err)
	assert.Equal(t, exec.ID, turn.NodeExecutionID, "acceptance captures the exact session record")

	close(release)
	done := f.waitStatus(turn.ID, instance.TurnCompleted)
	require.NotNil(t, done.Reply)
	assert.Equal(t, "Sure, I can help.", *done.Reply)
	assert.False(t, done.SessionCompleted)
	assert.NotNil(t, done.CompletedAt)

	got, err := f.svc.TurnResult(convoCtx(), f.instanceID, turn.ID)
	require.NoError(t, err)
	assert.Equal(t, done, got)

	require.Eventually(t, func() bool { return len(f.bus.statusesAt("assistant")) > 0 }, 5*time.Second, time.Millisecond)
	assistant := f.bus.statusesAt("assistant")
	require.Equal(t, []instance.TurnStatus{instance.TurnCompleted}, assistant,
		"the result must be stored BEFORE the assistant interactive.message is published")
	stored, err := f.nodeExecs.GetByInstanceAndNode(context.Background(), f.instanceID, "interact")
	require.NoError(t, err)
	msgs := extractMessages(t, stored.LLMConversation)
	assert.Equal(t, "Help me", msgs[len(msgs)-2]["content"])
}

func TestAcceptMessage_SessionCompletionCapturesOutputBeforeEnded(t *testing.T) {
	f := newTurnFixture(t, true, true)
	f.llm.streamCallFn = cannedSentinelStream("Done. ", map[string]any{"summary": "ok"}, "sess-2")

	turn, err := f.svc.AcceptMessage(convoCtx(), f.instanceID, "finish")
	require.NoError(t, err)
	done := f.waitStatus(turn.ID, instance.TurnCompleted)
	assert.True(t, done.SessionCompleted)
	assert.Equal(t, map[string]any{"summary": "ok"}, done.Output)
	require.Eventually(t, func() bool {
		inst, err := f.instances.Get(context.Background(), f.instanceID)
		return err == nil && inst.State == instance.StateQueued
	}, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, []instance.TurnStatus{instance.TurnCompleted}, f.bus.statusesAt("ended"),
		"the completed result is stored before interactive.ended is published")
}

func TestHistory_ReturnsCurrentConversationForOwner(t *testing.T) {
	f := newTurnFixture(t, true, true)
	h, err := f.svc.History(convoCtx(), f.instanceID)
	require.NoError(t, err)
	assert.Equal(t, f.instanceID, h.InstanceID)
	assert.Equal(t, "interact", h.NodeID)
	msgs := extractMessages(t, h.Conversation)
	require.Len(t, msgs, 2)
	assert.Equal(t, "Hello! How can I help you?", msgs[1]["content"])
}

func TestSendMessageSync_ReturnsCapturedTurn(t *testing.T) {
	f := newTurnFixture(t, true, false) // the synchronous send needs no lifetime
	f.llm.streamCallFn = cannedStream([]string{"Sync reply"}, 1, 1)

	turn, err := f.svc.SendMessageSync(convoCtx(), f.instanceID, "hi")
	require.NoError(t, err)
	assert.Equal(t, instance.TurnCompleted, turn.Status)
	require.NotNil(t, turn.Reply)
	assert.Equal(t, "Sync reply", *turn.Reply)
	stored, err := f.store.Get(context.Background(), f.instanceID, turn.ID)
	require.NoError(t, err)
	assert.Equal(t, instance.TurnCompleted, stored.Status)
	assert.Equal(t, "Sync reply", *stored.Reply)
}

// --- success ----------------------------------------------------------------

func TestHandleMessage_RecordsNoTurn(t *testing.T) {
	f := newTurnFixture(t, true, true)
	f.llm.streamCallFn = cannedStream([]string{"x"}, 1, 1)
	require.NoError(t, f.handler.HandleMessage(convoCtx(), f.instanceID, "legacy send"))
	assert.Empty(t, f.store.all(), "the synchronous websocket/MCP send keeps its behaviour and records nothing")
}

func TestHistory_PublicViewerMayRead(t *testing.T) {
	f := newTurnFixture(t, true, true)
	f.mutateInstance(func(i *instance.Instance) { i.Visibility = instance.VisibilityPublic })
	h, err := f.svc.History(otherUserCtx(), f.instanceID)
	require.NoError(t, err)
	assert.Equal(t, "interact", h.NodeID)
}

// --- failure ----------------------------------------------------------------

func TestAcceptMessage_OverlappingSendRefusedWithoutRecording(t *testing.T) {
	f := newTurnFixture(t, true, true)
	entered, release := make(chan struct{}, 2), make(chan struct{})
	f.llm.streamCallFn = blockingStream(entered, release, "first")

	first, err := f.svc.AcceptMessage(convoCtx(), f.instanceID, "first")
	require.NoError(t, err)
	<-entered

	_, err = f.svc.AcceptMessage(convoCtx(), f.instanceID, "second")
	assert.ErrorIs(t, err, instance.ErrInteractiveTurnInProgress)
	assert.Len(t, f.store.all(), 1, "a refused overlap records no turn")

	close(release)
	f.waitStatus(first.ID, instance.TurnCompleted)
	assert.Len(t, f.llm.getCapturedReqs(), 1)
}

func TestAcceptMessage_AuthAndStateGatesRecordNothing(t *testing.T) {
	cases := []struct {
		name    string
		ctx     func() context.Context
		mutate  func(*instance.Instance)
		wantErr error
	}{
		{"non-viewer gets not found", otherUserCtx, nil, instance.ErrNotFound},
		{"public viewer who may not intervene is forbidden", otherUserCtx,
			func(i *instance.Instance) { i.Visibility = instance.VisibilityPublic }, instance.ErrForbidden},
		{"not waiting", convoCtx, func(i *instance.Instance) { i.State = instance.StateCompleted }, instance.ErrNotInteractiveWait},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newTurnFixture(t, true, true)
			f.llm.streamCallFn = cannedStream([]string{"x"}, 1, 1)
			if tc.mutate != nil {
				f.mutateInstance(tc.mutate)
			}
			_, err := f.svc.AcceptMessage(tc.ctx(), f.instanceID, "hello")
			assert.ErrorIs(t, err, tc.wantErr)
			assert.Empty(t, f.store.all())
			assert.Empty(t, f.llm.getCapturedReqs())
		})
	}
}

func TestAcceptMessage_EmptyContentRejected(t *testing.T) {
	f := newTurnFixture(t, true, true)
	for _, content := range []string{"", "   ", "\n\t"} {
		_, err := f.svc.AcceptMessage(convoCtx(), f.instanceID, content)
		assert.ErrorIs(t, err, engine.ErrEmptyMessage, "content %q", content)
	}
	assert.Empty(t, f.store.all())
	assert.Empty(t, f.llm.getCapturedReqs())
}

func TestTurnResult_HiddenFromNonViewerAndScopedToInstance(t *testing.T) {
	f := newTurnFixture(t, true, true)
	f.llm.streamCallFn = cannedStream([]string{"x"}, 1, 1)
	turn, err := f.svc.AcceptMessage(convoCtx(), f.instanceID, "hi")
	require.NoError(t, err)
	f.waitStatus(turn.ID, instance.TurnCompleted)

	_, err = f.svc.TurnResult(otherUserCtx(), f.instanceID, turn.ID)
	assert.ErrorIs(t, err, instance.ErrNotFound, "a caller who cannot view the run learns nothing")
	_, err = f.svc.TurnResult(convoCtx(), f.instanceID, uuid.New())
	assert.ErrorIs(t, err, instance.ErrTurnNotFound)
	_, err = f.svc.TurnResult(convoCtx(), uuid.New(), turn.ID)
	assert.ErrorIs(t, err, instance.ErrNotFound)
}

func TestHistory_NonViewerGetsNotFound(t *testing.T) {
	f := newTurnFixture(t, true, true)
	_, err := f.svc.History(otherUserCtx(), f.instanceID)
	assert.ErrorIs(t, err, instance.ErrNotFound)
}

func TestHistory_NoCurrentNodeIsNotInteractiveWait(t *testing.T) {
	f := newTurnFixture(t, true, true)
	f.mutateInstance(func(i *instance.Instance) { i.CurrentNodeID = nil })
	_, err := f.svc.History(convoCtx(), f.instanceID)
	assert.ErrorIs(t, err, instance.ErrNotInteractiveWait)
}

func TestAcceptMessage_RefusedBeforeLifetime(t *testing.T) {
	f := newTurnFixture(t, true, false)
	f.llm.streamCallFn = cannedStream([]string{"x"}, 1, 1)
	_, err := f.svc.AcceptMessage(convoCtx(), f.instanceID, "hello")
	assert.ErrorIs(t, err, engine.ErrTurnServiceNotStarted)
	assert.Empty(t, f.store.all())
	assert.Empty(t, f.llm.getCapturedReqs(), "no turn may run on a background context")
}

func TestAcceptMessage_RefusedWithoutStore(t *testing.T) {
	f := newTurnFixture(t, false, true)
	_, err := f.svc.AcceptMessage(convoCtx(), f.instanceID, "hello")
	assert.ErrorIs(t, err, engine.ErrTurnServiceNotStarted)
	_, err = f.svc.TurnResult(convoCtx(), f.instanceID, uuid.New())
	assert.ErrorIs(t, err, engine.ErrTurnServiceNotStarted)
	_, err = f.svc.SendMessageSync(convoCtx(), f.instanceID, "hello")
	assert.ErrorIs(t, err, engine.ErrTurnServiceNotStarted)
}

func TestAcceptMessage_RefusedAfterLifetimeEnds(t *testing.T) {
	f := newTurnFixture(t, true, true)
	f.stop()
	_, err := f.svc.AcceptMessage(convoCtx(), f.instanceID, "hello")
	assert.ErrorIs(t, err, engine.ErrTurnServiceNotStarted)
}

func TestAcceptMessage_StoreCreateFailureReleasesGuard(t *testing.T) {
	f := newTurnFixture(t, true, true)
	f.store.createErr = errors.New("disk full")
	_, err := f.svc.AcceptMessage(convoCtx(), f.instanceID, "hello")
	require.ErrorContains(t, err, "disk full")
	f.store.createErr = nil
	f.llm.streamCallFn = cannedStream([]string{"x"}, 1, 1)
	turn, err := f.svc.AcceptMessage(convoCtx(), f.instanceID, "again")
	require.NoError(t, err, "a failed record must release the turn guard")
	f.waitStatus(turn.ID, instance.TurnCompleted)
}

// --- error ------------------------------------------------------------------

func TestAcceptMessage_ProviderFailureStoresCodedFailurePublishesErrorAndReleasesGuard(t *testing.T) {
	f := newTurnFixture(t, true, true)
	// A turn has a full identity only under a durable lease (whose generation
	// it carries). Production does not wire a lease store yet; see the PR.
	f.handler.(turnLeaseSetter).SetTurnLeases(engine.NewMemoryTurnLeaseStore(), time.Minute)
	var accepted engine.InteractiveTurnIdentity
	f.llm.streamCallFn = func(ctx context.Context, _ engine.ChatRequest) (<-chan engine.ChatChunk, error) {
		accepted, _ = engine.TurnIdentityFromContext(ctx)
		if lease, ok := engine.TurnLeaseFromContext(ctx); ok {
			accepted.Generation = lease.Generation
		}
		return nil, errors.New("upstream returned 500: secret-internal-detail")
	}

	turn, err := f.svc.AcceptMessage(convoCtx(), f.instanceID, "hello")
	require.NoError(t, err, "acceptance succeeds; the failure happens after the 202")
	failed := f.waitStatus(turn.ID, instance.TurnFailed)
	assert.Equal(t, "UPSTREAM_ERROR", failed.ErrorCode)
	assert.Equal(t, defaultClientMessage, failed.ErrorMessage)
	assert.NotContains(t, failed.ErrorMessage, "secret-internal-detail")

	require.Eventually(t, func() bool {
		return len(f.bus.eventsOfType(f.instanceID, engine.EventTypeInteractiveError)) == 1
	}, 5*time.Second, 10*time.Millisecond)
	ev := f.bus.eventsOfType(f.instanceID, engine.EventTypeInteractiveError)[0]
	data, ok := ev.Data.(map[string]any)
	require.True(t, ok, "event data is a map, got %T", ev.Data)
	assert.Equal(t, defaultClientMessage, data["message"])
	assert.Equal(t, "UPSTREAM_ERROR", data["code"])
	assert.Equal(t, turn.ID.String(), data["turnId"])
	// The detached failure carries the accepted turn identity, as the
	// synchronous stream's error frame does (InteractiveTurnError).
	require.NoError(t, accepted.Validate(), "the provider ran under the accepted identity")
	assert.Equal(t, accepted.RunID.String(), data["instanceId"])
	assert.Equal(t, accepted.NodeID, data["nodeId"])
	assert.Equal(t, accepted.InvocationID.String(), data["invocationId"])
	assert.Equal(t, accepted.RequestID.String(), data["requestId"])
	assert.Equal(t, accepted.TurnIndex, data["turnIndex"])
	assert.Equal(t, accepted.Generation, data["generation"])
	assert.NotContains(t, fmt.Sprint(data), "secret-internal-detail")
	assert.Equal(t, []instance.TurnStatus{instance.TurnFailed}, f.bus.statusesAt("error"),
		"the failure is stored before interactive.error is published")

	f.llm.streamCallFn = cannedStream([]string{"recovered"}, 1, 1)
	var next instance.InteractiveTurn
	require.Eventually(t, func() bool {
		var err error
		next, err = f.svc.AcceptMessage(convoCtx(), f.instanceID, "again")
		return err == nil
	}, 5*time.Second, 10*time.Millisecond, "the guard must be released after a failed detached turn")
	done := f.waitStatus(next.ID, instance.TurnCompleted)
	assert.Equal(t, "recovered", *done.Reply)
}

func TestSendMessageSync_FailureReturnsFailedTurnWithoutBusError(t *testing.T) {
	f := newTurnFixture(t, true, false)
	f.llm.streamCallFn = func(context.Context, engine.ChatRequest) (<-chan engine.ChatChunk, error) {
		return nil, errors.New("boom")
	}
	turn, err := f.svc.SendMessageSync(convoCtx(), f.instanceID, "hi")
	require.ErrorContains(t, err, "boom")
	assert.Equal(t, instance.TurnFailed, turn.Status)
	assert.Equal(t, "UPSTREAM_ERROR", turn.ErrorCode)
	stored, gerr := f.store.Get(context.Background(), f.instanceID, turn.ID)
	require.NoError(t, gerr)
	assert.Equal(t, instance.TurnFailed, stored.Status)
	assert.Empty(t, f.bus.eventsOfType(f.instanceID, engine.EventTypeInteractiveError),
		"the synchronous caller receives the error itself")
	f.llm.streamCallFn = cannedStream([]string{"ok"}, 1, 1)
	_, err = f.svc.SendMessageSync(convoCtx(), f.instanceID, "again")
	require.NoError(t, err, "the guard is released after a failed synchronous turn")
}

func TestClassifyTurnFailure(t *testing.T) {
	cases := []struct {
		err     error
		code    string
		message string
	}{
		{fmt.Errorf("x: %w", instance.ErrNotFound), "NOT_FOUND", "Session not found"},
		{fmt.Errorf("x: %w", instance.ErrForbidden), "FORBIDDEN", defaultClientMessage},
		{fmt.Errorf("x: %w", instance.ErrNotInteractiveWait), "NOT_INTERACTIVE_WAIT", "No active interactive session"},
		{fmt.Errorf("x: %w", instance.ErrInteractiveTurnInProgress), "CONFLICT", "A turn is already in progress; wait for the current response before sending again."},
		{fmt.Errorf("x: %w", context.Canceled), "TURN_INTERRUPTED", defaultClientMessage},
		{fmt.Errorf("x: %w", context.DeadlineExceeded), "TURN_INTERRUPTED", defaultClientMessage},
		{errors.New("database is locked"), "INTERNAL_ERROR", defaultClientMessage},
	}
	for _, tc := range cases {
		code, msg := engine.ClassifyTurnFailure(tc.err)
		assert.Equal(t, tc.code, code, "%v", tc.err)
		assert.Equal(t, tc.message, msg, "%v", tc.err)
	}
	code, msg := engine.ClassifyTurnFailure(nil)
	assert.Empty(t, code)
	assert.Empty(t, msg)
}

// --- edge cases -------------------------------------------------------------

func TestAcceptMessage_RequestCancellationDoesNotCancelTurn(t *testing.T) {
	f := newTurnFixture(t, true, true)
	entered, release := make(chan struct{}, 1), make(chan struct{})
	f.llm.streamCallFn = blockingStream(entered, release, "survived")

	reqCtx, cancelReq := context.WithCancel(convoCtx())
	turn, err := f.svc.AcceptMessage(reqCtx, f.instanceID, "hello")
	require.NoError(t, err)
	<-entered
	cancelReq() // the client went away after the 202
	close(release)

	done := f.waitStatus(turn.ID, instance.TurnCompleted)
	assert.Equal(t, "survived", *done.Reply)
}

func TestAcceptMessage_DetachedTurnKeepsCallerIdentityAndInstanceScope(t *testing.T) {
	f := newTurnFixture(t, true, true)
	var gotInstance uuid.UUID
	var gotUser uuid.UUID
	f.llm.streamCallFn = func(ctx context.Context, _ engine.ChatRequest) (<-chan engine.ChatChunk, error) {
		gotInstance, _ = engine.InstanceIDFromContext(ctx)
		if id, ok := identity.FromContext(ctx); ok {
			gotUser = id.UserID
		}
		ch := make(chan engine.ChatChunk, 2)
		ch <- engine.ChatChunk{Token: "x"}
		ch <- engine.ChatChunk{Done: true}
		close(ch)
		return ch, nil
	}
	turn, err := f.svc.AcceptMessage(convoCtx(), f.instanceID, "hello")
	require.NoError(t, err)
	f.waitStatus(turn.ID, instance.TurnCompleted)
	assert.Equal(t, f.instanceID, gotInstance)
	assert.Equal(t, convoTestOwner, gotUser)
}

func TestAcceptMessage_LifetimeCancellationInterruptsAndReleasesGuard(t *testing.T) {
	f := newTurnFixture(t, true, true)
	entered, release := make(chan struct{}, 1), make(chan struct{})
	defer close(release)
	f.llm.streamCallFn = blockingStream(entered, release, "never")

	turn, err := f.svc.AcceptMessage(convoCtx(), f.instanceID, "hello")
	require.NoError(t, err)
	<-entered
	f.stop() // server shutdown

	failed := f.waitStatus(turn.ID, instance.TurnFailed)
	assert.Equal(t, "TURN_INTERRUPTED", failed.ErrorCode)
	require.Eventually(t, func() bool {
		evs := f.bus.eventsOfType(f.instanceID, engine.EventTypeInteractiveError)
		return len(evs) == 1 && evs[0].Data.(map[string]any)["code"] == "TURN_INTERRUPTED"
	}, 5*time.Second, 10*time.Millisecond)

	f.llm.streamCallFn = cannedStream([]string{"after"}, 1, 1)
	require.Eventually(t, func() bool {
		return f.handler.HandleMessage(convoCtx(), f.instanceID, "after shutdown") == nil
	}, 5*time.Second, 10*time.Millisecond, "the interrupted turn released the guard")
}

func TestWaitDetachedTurns_JoinsInterruptedTurnAndRefusesNewOnes(t *testing.T) {
	f := newTurnFixture(t, true, true)
	entered, release := make(chan struct{}, 1), make(chan struct{})
	defer close(release)
	f.llm.streamCallFn = blockingStream(entered, release, "never")
	turn, err := f.svc.AcceptMessage(convoCtx(), f.instanceID, "hello")
	require.NoError(t, err)
	<-entered

	waiter, ok := f.handler.(detachedWaiter)
	require.True(t, ok)
	f.stop()
	assert.True(t, waiter.WaitDetachedTurns(5*time.Second))
	stored, err := f.store.Get(context.Background(), f.instanceID, turn.ID)
	require.NoError(t, err)
	assert.Equal(t, instance.TurnFailed, stored.Status, "the outcome is recorded before WaitDetachedTurns returns")

	_, err = f.svc.AcceptMessage(convoCtx(), f.instanceID, "late")
	assert.ErrorIs(t, err, engine.ErrTurnServiceNotStarted)
}

func TestWaitDetachedTurns_TimesOutWhileTurnRuns(t *testing.T) {
	f := newTurnFixture(t, true, true)
	entered, release := make(chan struct{}, 1), make(chan struct{})
	f.llm.streamCallFn = blockingStream(entered, release, "slow")
	turn, err := f.svc.AcceptMessage(convoCtx(), f.instanceID, "hello")
	require.NoError(t, err)
	<-entered
	assert.False(t, f.handler.(detachedWaiter).WaitDetachedTurns(50*time.Millisecond))
	_, err = f.svc.AcceptMessage(convoCtx(), f.instanceID, "after joining began")
	assert.ErrorIs(t, err, engine.ErrTurnServiceNotStarted, "joining closes admission even while the lifetime is live")
	assert.Len(t, f.store.all(), 1)
	close(release)
	f.waitStatus(turn.ID, instance.TurnCompleted)
}

func TestTurnResult_SurvivesNodeAdvanceAndBackToBackTurns(t *testing.T) {
	f := newTurnFixture(t, true, true)
	f.llm.streamCallFn = cannedStream([]string{"first reply"}, 1, 1)
	t1, err := f.svc.AcceptMessage(convoCtx(), f.instanceID, "one")
	require.NoError(t, err)
	f.waitStatus(t1.ID, instance.TurnCompleted)

	f.llm.streamCallFn = cannedStream([]string{"second reply"}, 1, 1)
	var t2 instance.InteractiveTurn
	require.Eventually(t, func() bool {
		t2, err = f.svc.AcceptMessage(convoCtx(), f.instanceID, "two")
		return err == nil
	}, 5*time.Second, 10*time.Millisecond)
	f.waitStatus(t2.ID, instance.TurnCompleted)

	other := "elsewhere"
	f.mutateInstance(func(i *instance.Instance) {
		i.CurrentNodeID = &other
		i.State = instance.StateCompleted
	})

	r1, err := f.svc.TurnResult(convoCtx(), f.instanceID, t1.ID)
	require.NoError(t, err)
	assert.Equal(t, "first reply", *r1.Reply)
	assert.Equal(t, "interact", r1.NodeID)
	r2, err := f.svc.TurnResult(convoCtx(), f.instanceID, t2.ID)
	require.NoError(t, err)
	assert.Equal(t, "second reply", *r2.Reply)
}

// Inspect the actual logger and serialized sinks, not an error sanitizer helper.
func TestAcceptedTurn_ProviderAndStoreFailuresNeverLogCredentials(t *testing.T) {
	secrets := []string{"sk-test-SYNTHETIC-0001", "user:SYNTHETIC-PW", "SYNTHETIC-QUERY-SECRET", "distinctive-provider-response-body"}
	fault := errors.New("provider https://user:SYNTHETIC-PW@example.invalid/x?api_key=SYNTHETIC-QUERY-SECRET sk-test-SYNTHETIC-0001 distinctive-provider-response-body")
	for _, mode := range []string{"provider", "complete", "fail"} {
		t.Run(mode, func(t *testing.T) {
			var logs bytes.Buffer
			old := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
			t.Cleanup(func() { slog.SetDefault(old) })
			f := newTurnFixture(t, true, true)
			f.llm.streamCallFn = cannedStream([]string{"safe reply"}, 1, 1)
			if mode == "provider" || mode == "fail" {
				f.llm.streamCallFn = func(context.Context, engine.ChatRequest) (<-chan engine.ChatChunk, error) { return nil, fault }
			}
			if mode == "complete" {
				f.store.completeErr = fault
				f.store.completeFailures = -1
			}
			if mode == "fail" {
				f.store.failErr = fault
			}
			tr, err := f.svc.AcceptMessage(convoCtx(), f.instanceID, "safe input")
			require.NoError(t, err)
			f.join()
			result, err := f.svc.TurnResult(convoCtx(), f.instanceID, tr.ID)
			require.NoError(t, err)
			resultJSON, err := json.Marshal(result)
			require.NoError(t, err)
			eventsJSON, err := json.Marshal(f.bus.eventsOfType(f.instanceID, engine.EventTypeInteractiveError))
			require.NoError(t, err)
			for _, secret := range secrets {
				assert.NotContains(t, logs.String(), secret, "logger sink")
				assert.NotContains(t, string(resultJSON), secret, "stored/result sink")
				assert.NotContains(t, string(eventsJSON), secret, "bus sink")
			}
			assert.Contains(t, logs.String(), f.instanceID.String(), "safe log context must reach the actual sink")
			assert.Contains(t, logs.String(), tr.ID.String())
			code := "UPSTREAM_ERROR"
			if mode != "provider" {
				code = "INTERNAL_ERROR"
			}
			assert.Contains(t, logs.String(), code)
			if mode == "fail" {
				assert.Equal(t, instance.TurnPending, result.Status)
				assert.Empty(t, f.bus.statusesAt("error"))
			} else {
				assert.Equal(t, instance.TurnFailed, result.Status)
				assert.Equal(t, code, result.ErrorCode)
				assert.Equal(t, defaultClientMessage, result.ErrorMessage)
			}
		})
	}
}

func TestAcceptMessage_GroupSessionResultSurvivesAttemptChange(t *testing.T) {
	g := newGroupConvoFixture(t, true, true)
	store := newMemTurnRepo()
	g.handler.(turnStoreSetter).SetTurnStore(store)
	svc := g.handler.(engine.InteractiveTurnService)
	life, stop := context.WithCancel(context.Background())
	defer stop()
	svc.SetLifetimeContext(life)
	g.agent.streamCallFn = cannedStreamWithSession([]string{"Fixed ", "it."}, "agent-sess-2")

	turn, err := svc.AcceptMessage(convoCtx(), g.parentID, "please keep both sides")
	require.NoError(t, err)
	assert.Equal(t, g.sessionRow, turn.NodeExecutionID, "the group session record, never the wait trace")
	require.Eventually(t, func() bool {
		tr, err := store.Get(context.Background(), g.parentID, turn.ID)
		return err == nil && tr.Status == instance.TurnCompleted
	}, 5*time.Second, 10*time.Millisecond)

	h, err := svc.History(convoCtx(), g.parentID)
	require.NoError(t, err)
	assert.Equal(t, "g1", h.NodeID)
	assert.Equal(t, "group_resolution", h.Conversation["kind"], "history reads the resolution session, not the wait trace")

	run, err := g.groups.GetByParentNode(context.Background(), g.parentID, "g1")
	require.NoError(t, err)
	run.Gather.ActiveSession = &instance.ResolutionSessionRef{GroupRunID: run.ID, MergeIndex: 1, Attempt: 2, InstanceID: g.parentID, NodeID: "g1"}
	g.groups.put(run)

	got, err := svc.TurnResult(convoCtx(), g.parentID, turn.ID)
	require.NoError(t, err)
	assert.Equal(t, instance.TurnCompleted, got.Status)
	assert.Equal(t, "Fixed it.", *got.Reply)
}
