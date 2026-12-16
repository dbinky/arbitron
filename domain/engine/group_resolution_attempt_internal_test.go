package engine

import (
	"context"
	"errors"
	"testing"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The automatic-restart case of the bridge integration test reads the
// resolution's execution by its attempt number. That read rests on three
// helpers without direct coverage: nextNodeAttempt numbered the attempt-2
// resolution record in the first place, latestNodeExecution supplies it, and
// findGroupSessionExec is how recovery re-finds that record after a restart.
// These tests pin their unhappy paths: bad input, a failing repository, and
// the edges of the numbering and matching rules.

// errListRepo fails ListByInstance, the only repository call the helpers
// under test make.
type errListRepo struct {
	instance.NodeExecutionRepository
	err error
}

func (r errListRepo) ListByInstance(context.Context, uuid.UUID) ([]instance.NodeExecution, error) {
	return nil, r.err
}

// staticExecRepo serves a fixed slice of records; only ListByInstance is
// called by the helpers under test.
type staticExecRepo struct {
	instance.NodeExecutionRepository
	rows []instance.NodeExecution
}

func newStaticExecRepo(rows []instance.NodeExecution) *staticExecRepo {
	return &staticExecRepo{rows: rows}
}

func (r *staticExecRepo) ListByInstance(_ context.Context, instanceID uuid.UUID) ([]instance.NodeExecution, error) {
	var out []instance.NodeExecution
	for _, e := range r.rows {
		if e.InstanceID == instanceID {
			out = append(out, e)
		}
	}
	return out, nil
}

func nodeExecutionRow(instanceID uuid.UUID, nodeID string, attempt int) instance.NodeExecution {
	return instance.NodeExecution{ID: uuid.New(), InstanceID: instanceID, NodeID: nodeID, Attempt: attempt}
}

func TestLatestNodeExecution_BadInputEdgesAndRepositoryErrors(t *testing.T) {
	ctx := context.Background()
	instID, otherInst := uuid.New(), uuid.New()
	repo := newStaticExecRepo([]instance.NodeExecution{
		nodeExecutionRow(otherInst, "g1", 7), // another instance entirely
		nodeExecutionRow(instID, "other", 9), // another node, higher attempt
	})
	// No record of the node at all: (nil, nil), not an error.
	latest, err := latestNodeExecution(ctx, repo, instID, "g1")
	require.NoError(t, err)
	assert.Nil(t, latest)

	repo = newStaticExecRepo(nil)
	latest, err = latestNodeExecution(ctx, repo, instID, "g1")
	require.NoError(t, err)
	assert.Nil(t, latest)

	// The node's record is the one with the highest attempt, whatever the
	// repository order is; other nodes' higher attempts never win.
	repo = newStaticExecRepo([]instance.NodeExecution{
		nodeExecutionRow(instID, "g1", 1),
		nodeExecutionRow(instID, "g1", 2),
		nodeExecutionRow(instID, "other", 5),
		nodeExecutionRow(instID, "g1", 1),
	})
	latest, err = latestNodeExecution(ctx, repo, instID, "g1")
	require.NoError(t, err)
	require.NotNil(t, latest)
	assert.Equal(t, 2, latest.Attempt)

	// A failing dependency surfaces: the helper never hides a read error.
	boom := errors.New("list failed")
	_, err = latestNodeExecution(ctx, errListRepo{err: boom}, instID, "g1")
	require.ErrorIs(t, err, boom)
}

func TestNextNodeAttempt_NumbersOnePastTheNewestRecord(t *testing.T) {
	ctx := context.Background()
	instID := uuid.New()

	// Nothing recorded: the first record is attempt 1.
	repo := newStaticExecRepo(nil)
	attempt, err := nextNodeAttempt(ctx, repo, instID, "g1")
	require.NoError(t, err)
	assert.Equal(t, 1, attempt)

	// Records of other nodes (or other instances) do not number this node.
	repo = newStaticExecRepo([]instance.NodeExecution{
		nodeExecutionRow(uuid.New(), "g1", 4),
		nodeExecutionRow(instID, "other", 9),
	})
	attempt, err = nextNodeAttempt(ctx, repo, instID, "g1")
	require.NoError(t, err)
	assert.Equal(t, 1, attempt)

	// The group node's wait trace is attempt 1, so the resolution session
	// the bridge opens after it is numbered attempt 2.
	repo = newStaticExecRepo([]instance.NodeExecution{nodeExecutionRow(instID, "g1", 1)})
	attempt, err = nextNodeAttempt(ctx, repo, instID, "g1")
	require.NoError(t, err)
	assert.Equal(t, 2, attempt)

	boom := errors.New("list failed")
	_, err = nextNodeAttempt(ctx, errListRepo{err: boom}, instID, "g1")
	require.ErrorIs(t, err, boom)
}

func TestFindGroupSessionExec_BadInputMismatchAndErrors(t *testing.T) {
	ctx := context.Background()
	instID, runID := uuid.New(), uuid.New()
	ref := instance.ResolutionSessionRef{GroupRunID: runID, InstanceID: instID, NodeID: "g1", MergeIndex: 0, Attempt: 2}
	resolutionConversation := func(runID uuid.UUID, mergeIndex, attempt int) map[string]any {
		return map[string]any{
			ConversationKeyKind:       ConversationKindGroupResolution,
			ConversationKeyGroupRunID: runID.String(),
			ConversationKeyMergeIndex: mergeIndex,
			ConversationKeyAttempt:    attempt,
		}
	}

	// No records: no session, no error.
	repo := newStaticExecRepo(nil)
	exec, err := findGroupSessionExec(ctx, repo, ref)
	require.NoError(t, err)
	assert.Nil(t, exec)

	// Malformed group-resolution conversations never match: a record with a
	// broken identity must be skipped, not misread as the wanted session.
	repo = newStaticExecRepo([]instance.NodeExecution{
		{ID: uuid.New(), InstanceID: instID, NodeID: "g1", Attempt: 2, LLMConversation: map[string]any{
			ConversationKeyKind:       ConversationKindGroupResolution,
			ConversationKeyGroupRunID: "not-a-uuid",
			ConversationKeyMergeIndex: 0,
			ConversationKeyAttempt:    2,
		}},
		{ID: uuid.New(), InstanceID: instID, NodeID: "g1", Attempt: 3, LLMConversation: map[string]any{
			ConversationKeyKind:       ConversationKindGroupResolution,
			ConversationKeyGroupRunID: runID.String(),
			ConversationKeyMergeIndex: 0,
			ConversationKeyAttempt:    0, // below the identity's lower bound
		}},
		{ID: uuid.New(), InstanceID: instID, NodeID: "g1", Attempt: 4, LLMConversation: nil},
	})
	exec, err = findGroupSessionExec(ctx, repo, ref)
	require.NoError(t, err)
	assert.Nil(t, exec)

	// A session of the same run but another merge or attempt is not the
	// wanted one, and neither is the same identity recorded on another node.
	repo = newStaticExecRepo([]instance.NodeExecution{
		{ID: uuid.New(), InstanceID: instID, NodeID: "g1", Attempt: 2, LLMConversation: resolutionConversation(runID, 1, 1)},
		{ID: uuid.New(), InstanceID: instID, NodeID: "g1", Attempt: 3, LLMConversation: resolutionConversation(runID, 0, 1)},
		{ID: uuid.New(), InstanceID: instID, NodeID: "other", Attempt: 2, LLMConversation: resolutionConversation(runID, 0, 2)},
	})
	exec, err = findGroupSessionExec(ctx, repo, ref)
	require.NoError(t, err)
	assert.Nil(t, exec)

	// The one record whose full identity matches is found.
	want := instance.NodeExecution{ID: uuid.New(), InstanceID: instID, NodeID: "g1", Attempt: 2,
		LLMConversation: resolutionConversation(runID, 0, 2)}
	repo = newStaticExecRepo([]instance.NodeExecution{
		nodeExecutionRow(instID, "g1", 1),
		want,
		nodeExecutionRow(instID, "g1", 1),
	})
	exec, err = findGroupSessionExec(ctx, repo, ref)
	require.NoError(t, err)
	require.NotNil(t, exec)
	assert.Equal(t, want.ID, exec.ID)

	boom := errors.New("list failed")
	_, err = findGroupSessionExec(ctx, errListRepo{err: boom}, ref)
	require.ErrorIs(t, err, boom)
}
