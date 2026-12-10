package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var _ instance.InteractiveWaitCompleter = (*QueueRepo)(nil)

// waitSession is a run parked at node "work" plus that node's session record
// holding a pre-turn conversation and no output.
type waitSession struct {
	instRepo  *InstanceRepo
	queueRepo *QueueRepo
	nodeRepo  *NodeExecutionRepo
	id        uuid.UUID
	exec      *instance.NodeExecution
}

func newWaitSession(t *testing.T, node string, state instance.State) waitSession {
	t.Helper()
	db := setupTestDB(t)
	s := waitSession{
		instRepo:  NewInstanceRepo(db.DB),
		queueRepo: NewQueueRepo(db.DB),
		nodeRepo:  NewNodeExecutionRepo(db.DB),
	}
	s.id = parentAt(t, s.instRepo, node, state)
	s.exec = &instance.NodeExecution{
		ID: uuid.New(), InstanceID: s.id, NodeID: "work", Attempt: 1,
		Status:          instance.NodeStatusSucceeded,
		LLMConversation: map[string]any{"messages": []any{map[string]any{"role": "user", "content": "pre-turn"}}},
		StartedAt:       time.Now().UTC().Truncate(time.Second),
	}
	require.NoError(t, s.nodeRepo.Create(context.Background(), s.exec))
	return s
}

// lateTurn is the record a refused turn tried to write.
func (s waitSession) lateTurn() *instance.NodeExecution {
	late := *s.exec
	late.Output = map[string]any{"summary": "late"}
	late.LLMConversation = map[string]any{"messages": []any{map[string]any{"role": "assistant", "content": "late <result>"}}}
	return &late
}

func (s waitSession) storedExec(t *testing.T) *instance.NodeExecution {
	t.Helper()
	got, err := s.nodeRepo.GetByInstanceAndNode(context.Background(), s.id, "work")
	require.NoError(t, err)
	return got
}

func TestCompleteInteractiveWaitAtNode_WaitingAtNodeStoresEverythingAndQueues(t *testing.T) {
	s := newWaitSession(t, "work", instance.StateWaiting)
	turn := s.lateTurn()

	ok, err := s.queueRepo.CompleteInteractiveWaitAtNode(context.Background(), s.id, "work", map[string]any{"work": map[string]any{"summary": "late"}}, turn)
	require.NoError(t, err)
	assert.True(t, ok)

	got, err := s.instRepo.Get(context.Background(), s.id)
	require.NoError(t, err)
	assert.Equal(t, instance.StateQueued, got.State)
	assert.Equal(t, map[string]any{"summary": "late"}, got.Variables["work"])
	assert.Nil(t, got.QueuedAt, "queued_at is left as the unconditional pair left it")
	stored := s.storedExec(t)
	assert.Equal(t, turn.Output, stored.Output)
	assert.Equal(t, turn.LLMConversation, stored.LLMConversation)
}

// A refused guard leaves EVERY persisted record unchanged, the session's
// conversation and output included: nothing of the late turn may resurface
// after an operator pause is resumed.
func TestCompleteInteractiveWaitAtNode_LostRaceLeavesRunAndSessionUntouched(t *testing.T) {
	cases := map[string]struct {
		node  string
		state instance.State
	}{
		"cancelled": {"work", instance.StateCancelled},
		"paused":    {"work", instance.StatePaused},
		"completed": {"work", instance.StateCompleted},
		"failed":    {"work", instance.StateFailed},
		"running":   {"work", instance.StateRunning},
		"queued":    {"work", instance.StateQueued},
		"elsewhere": {"later", instance.StateWaiting},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			s := newWaitSession(t, tc.node, tc.state)
			beforeRun, err := s.instRepo.Get(context.Background(), s.id)
			require.NoError(t, err)
			beforeExec := s.storedExec(t)

			ok, err := s.queueRepo.CompleteInteractiveWaitAtNode(context.Background(), s.id, "work", map[string]any{"work": "late"}, s.lateTurn())
			require.NoError(t, err)
			assert.False(t, ok)

			got, err := s.instRepo.Get(context.Background(), s.id)
			require.NoError(t, err)
			assert.Equal(t, tc.state, got.State)
			assert.Equal(t, beforeRun.Variables, got.Variables, "a losing completion must not write variables")
			after := s.storedExec(t)
			assert.Nil(t, after.Output, "the refused output is not stored")
			assert.Equal(t, beforeExec.LLMConversation, after.LLMConversation, "the pre-turn history is kept")
		})
	}
}

// A node-execution write failure rolls the run update back with it.
func TestCompleteInteractiveWaitAtNode_WriteFailureRollsTheRunBack(t *testing.T) {
	s := newWaitSession(t, "work", instance.StateWaiting)
	beforeRun, err := s.instRepo.Get(context.Background(), s.id)
	require.NoError(t, err)
	beforeExec := s.storedExec(t)

	missing := s.lateTurn()
	missing.ID = uuid.New() // no such record: the write matches no row

	ok, err := s.queueRepo.CompleteInteractiveWaitAtNode(context.Background(), s.id, "work", map[string]any{"work": "late"}, missing)
	require.Error(t, err)
	assert.False(t, ok)

	got, err := s.instRepo.Get(context.Background(), s.id)
	require.NoError(t, err)
	assert.Equal(t, instance.StateWaiting, got.State, "the run was not queued")
	assert.Equal(t, beforeRun.Variables, got.Variables, "the variables were not stored")
	assert.Equal(t, beforeExec, s.storedExec(t))
}

func TestCompleteInteractiveWaitAtNode_RefusesMalformedTurns(t *testing.T) {
	s := newWaitSession(t, "work", instance.StateWaiting)
	other := s.lateTurn()
	other.NodeID = "elsewhere"
	foreign := s.lateTurn()
	foreign.InstanceID = uuid.New()
	for name, tc := range map[string]struct {
		node string
		exec *instance.NodeExecution
	}{
		"empty node": {"", s.lateTurn()},
		"nil record": {"work", nil},
		"other node": {"work", other},
		"other run":  {"work", foreign},
	} {
		t.Run(name, func(t *testing.T) {
			ok, err := s.queueRepo.CompleteInteractiveWaitAtNode(context.Background(), s.id, tc.node, map[string]any{}, tc.exec)
			require.Error(t, err)
			assert.False(t, ok)
			ok, err = s.queueRepo.PersistInteractiveTurnAtNode(context.Background(), s.id, tc.node, tc.exec)
			require.Error(t, err)
			assert.False(t, ok)
			state, _ := stateAndQueuedAt(t, s.instRepo, s.id)
			assert.Equal(t, instance.StateWaiting, state)
			assert.Nil(t, s.storedExec(t).Output)
		})
	}
}

func TestPersistInteractiveTurnAtNode_WaitingWritesWithoutChangingTheRun(t *testing.T) {
	s := newWaitSession(t, "work", instance.StateWaiting)
	before, err := s.instRepo.Get(context.Background(), s.id)
	require.NoError(t, err)
	reply := *s.exec
	reply.LLMConversation = map[string]any{"messages": []any{map[string]any{"role": "assistant", "content": "hello"}}}

	ok, err := s.queueRepo.PersistInteractiveTurnAtNode(context.Background(), s.id, "work", &reply)
	require.NoError(t, err)
	assert.True(t, ok)

	assert.Equal(t, reply.LLMConversation, s.storedExec(t).LLMConversation)
	got, err := s.instRepo.Get(context.Background(), s.id)
	require.NoError(t, err)
	assert.Equal(t, instance.StateWaiting, got.State, "a non-completing reply leaves the run waiting")
	assert.Equal(t, before.Variables, got.Variables)
	assert.Equal(t, before.UpdatedAt, got.UpdatedAt)
}

// Owner decision G-37: a pause lets an in-flight turn finish and record its
// reply, so a non-completing reply is written while the run is paused at the
// session node, and the run stays paused.
func TestPersistInteractiveTurnAtNode_PausedAtNodeRecordsTheReply(t *testing.T) {
	s := newWaitSession(t, "work", instance.StatePaused)
	before, err := s.instRepo.Get(context.Background(), s.id)
	require.NoError(t, err)
	reply := s.lateTurn()

	ok, err := s.queueRepo.PersistInteractiveTurnAtNode(context.Background(), s.id, "work", reply)
	require.NoError(t, err)
	assert.True(t, ok)

	assert.Equal(t, reply.LLMConversation, s.storedExec(t).LLMConversation)
	got, err := s.instRepo.Get(context.Background(), s.id)
	require.NoError(t, err)
	assert.Equal(t, instance.StatePaused, got.State, "recording the reply leaves the run paused")
	assert.Equal(t, before.Variables, got.Variables)
	assert.Equal(t, before.UpdatedAt, got.UpdatedAt)
}

func TestPersistInteractiveTurnAtNode_RefusedWhenNotWaitingOrPausedAtNode(t *testing.T) {
	for name, tc := range map[string]struct {
		node  string
		state instance.State
	}{
		"cancelled":        {"work", instance.StateCancelled},
		"elsewhere":        {"later", instance.StateWaiting},
		"paused elsewhere": {"later", instance.StatePaused},
		"running":          {"work", instance.StateRunning},
	} {
		t.Run(name, func(t *testing.T) {
			s := newWaitSession(t, tc.node, tc.state)
			beforeExec := s.storedExec(t)
			reply := s.lateTurn()

			ok, err := s.queueRepo.PersistInteractiveTurnAtNode(context.Background(), s.id, "work", reply)
			require.NoError(t, err)
			assert.False(t, ok)
			assert.Equal(t, beforeExec, s.storedExec(t), "a refused reply leaves the session record untouched")
		})
	}
}
